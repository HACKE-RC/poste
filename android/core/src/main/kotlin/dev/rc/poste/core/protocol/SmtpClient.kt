package dev.rc.poste.core.protocol

import dev.rc.poste.core.mime.EncodedMessage
import dev.rc.poste.core.model.ServerConfig
import java.io.BufferedInputStream
import java.io.BufferedOutputStream
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.nio.charset.StandardCharsets
import java.util.Base64
import javax.net.ssl.SSLParameters
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/**
 * Direct RFC 5321 SMTP client supporting implicit TLS (port 465) and STARTTLS (port 587).
 * Never transmits credentials without TLS; performs RFC 5321 dot-stuffing on DATA.
 */
class SmtpClient(
    private val server: ServerConfig,
    private val connectTimeoutMs: Int = 15_000,
    private val readTimeoutMs: Int = 35_000,
) {
    fun send(
        username: String,
        password: String,
        fromAddress: String,
        encoded: EncodedMessage,
    ) = send(username, MailCredential.Password(password), fromAddress, encoded)

    fun send(
        username: String,
        credential: MailCredential,
        fromAddress: String,
        encoded: EncodedMessage,
    ) {
        withAuthenticatedSession(username, credential) { input, output ->
            sendAndRead(input, output, "MAIL FROM:<${sanitizeAddr(fromAddress)}>", 250)
            for (rcpt in encoded.envelopeRecipients) {
                sendAndRead(input, output, "RCPT TO:<${sanitizeAddr(rcpt)}>", 250, 251)
            }
            sendAndRead(input, output, "DATA", 354)
            writeDotStuffed(output, encoded.rawBytes)
            output.write("\r\n.\r\n".toByteArray(StandardCharsets.US_ASCII))
            output.flush()
            expectCode(readResponse(input), 250)
        }
    }

    /** Read-only SMTP TLS + AUTH verification (never sends mail). */
    fun verifyAuth(username: String, credential: MailCredential) {
        withAuthenticatedSession(username, credential) { _, _ -> }
    }

    private fun withAuthenticatedSession(
        username: String,
        credential: MailCredential,
        block: (BufferedInputStream, BufferedOutputStream) -> Unit,
    ) {
        var socket: Socket = if (server.useSmtpImplicitTls()) {
            openTlsSocket(server.smtpHost, server.smtpPort)
        } else {
            Socket().apply {
                connect(InetSocketAddress(server.smtpHost, server.smtpPort), connectTimeoutMs)
                soTimeout = readTimeoutMs
            }
        }
        try {
            var input = BufferedInputStream(socket.getInputStream(), 8 * 1024)
            var output = BufferedOutputStream(socket.getOutputStream(), 16 * 1024)

            expectCode(readResponse(input), 220)
            var ehlo = sendAndRead(input, output, "EHLO poste.local", 250)

            if (!server.useSmtpImplicitTls()) {
                if (ehlo.none { it.contains("STARTTLS", ignoreCase = true) }) {
                    throw IOException("${server.name} SMTP does not offer STARTTLS on port ${server.smtpPort}; refusing to send unencrypted.")
                }
                sendAndRead(input, output, "STARTTLS", 220)
                val tlsFactory = SSLSocketFactory.getDefault() as SSLSocketFactory
                socket = (tlsFactory.createSocket(socket, server.smtpHost, server.smtpPort, true) as SSLSocket).apply {
                    soTimeout = readTimeoutMs
                    sslParameters = SSLParameters().apply { endpointIdentificationAlgorithm = "HTTPS" }
                    startHandshake()
                }
                input = BufferedInputStream(socket.getInputStream(), 8 * 1024)
                output = BufferedOutputStream(socket.getOutputStream(), 16 * 1024)
                ehlo = sendAndRead(input, output, "EHLO poste.local", 250)
            }

            val authLine = ehlo.firstOrNull { it.contains("AUTH", ignoreCase = true) }.orEmpty()
            when (credential) {
                is MailCredential.Password -> {
                    if (authLine.contains("PLAIN", ignoreCase = true) || !authLine.contains("LOGIN", ignoreCase = true)) {
                        val payload = "\u0000$username\u0000${credential.password}".toByteArray(StandardCharsets.UTF_8)
                        val b64 = Base64.getEncoder().encodeToString(payload)
                        sendAndRead(input, output, "AUTH PLAIN $b64", 235)
                    } else {
                        sendAndRead(input, output, "AUTH LOGIN", 334)
                        sendAndRead(input, output, Base64.getEncoder().encodeToString(username.toByteArray(StandardCharsets.UTF_8)), 334)
                        sendAndRead(input, output, Base64.getEncoder().encodeToString(credential.password.toByteArray(StandardCharsets.UTF_8)), 235)
                    }
                }
                is MailCredential.OAuth2Bearer -> {
                    if (socket !is SSLSocket) {
                        throw IOException("Refusing SMTP OAuth2 authentication without TLS.")
                    }
                    if (!authLine.contains("XOAUTH2", ignoreCase = true)) {
                        throw IOException("${server.name} SMTP does not advertise XOAUTH2 authentication.")
                    }
                    val b64 = XOAuth2.encodePayload(username, credential.accessToken)
                    output.write("AUTH XOAUTH2 $b64\r\n".toByteArray(StandardCharsets.UTF_8))
                    output.flush()
                    val resp = readResponse(input)
                    val code = resp.lastOrNull().orEmpty().take(3).toIntOrNull() ?: -1
                    if (code == 334) {
                        // Finish Google error challenge with empty line so connection closes cleanly.
                        output.write("\r\n".toByteArray(StandardCharsets.US_ASCII))
                        output.flush()
                        runCatching { readResponse(input) }
                        throw IOException("Google SMTP authentication rejected; reconnect this account with Google.")
                    }
                    if (code != 235) {
                        throw IOException("Google SMTP authentication failed ($code); reconnect this account with Google.")
                    }
                }
            }

            block(input, output)
            runCatching { sendAndRead(input, output, "QUIT", 221) }
        } finally {
            runCatching { socket.close() }
        }
    }

    private fun writeDotStuffed(out: BufferedOutputStream, bytes: ByteArray) {
        var atLineStart = true
        for (b in bytes) {
            if (atLineStart && b == '.'.code.toByte()) {
                out.write('.'.code)
            }
            out.write(b.toInt() and 0xFF)
            atLineStart = (b == '\n'.code.toByte())
        }
    }

    private fun sendAndRead(input: BufferedInputStream, output: BufferedOutputStream, line: String, vararg expectedCodes: Int): List<String> {
        output.write(line.toByteArray(StandardCharsets.UTF_8))
        output.write("\r\n".toByteArray(StandardCharsets.US_ASCII))
        output.flush()
        val resp = readResponse(input)
        expectCode(resp, *expectedCodes)
        return resp
    }

    private fun readResponse(input: BufferedInputStream): List<String> {
        val lines = mutableListOf<String>()
        while (true) {
            val line = readLine(input) ?: throw IOException("SMTP server closed connection unexpectedly")
            lines += line
            if (line.length < 4 || line[3] != '-') break
        }
        return lines
    }

    private fun expectCode(lines: List<String>, vararg expected: Int) {
        val last = lines.lastOrNull().orEmpty()
        val code = last.take(3).toIntOrNull() ?: -1
        if (code !in expected) {
            throw IOException("SMTP error ($code): ${lines.joinToString(" / ")}")
        }
    }

    private fun readLine(input: BufferedInputStream): String? {
        val buf = ByteArrayOutputStream(128)
        while (true) {
            val b = input.read()
            if (b < 0) return if (buf.size() == 0) null else String(buf.toByteArray(), StandardCharsets.UTF_8)
            if (b == '\n'.code) break
            if (b != '\r'.code) buf.write(b)
        }
        return String(buf.toByteArray(), StandardCharsets.UTF_8)
    }

    private fun openTlsSocket(host: String, port: Int): SSLSocket {
        val factory = SSLSocketFactory.getDefault() as SSLSocketFactory
        val raw = Socket().apply {
            connect(InetSocketAddress(host, port), connectTimeoutMs)
            soTimeout = readTimeoutMs
        }
        return (factory.createSocket(raw, host, port, true) as SSLSocket).apply {
            soTimeout = readTimeoutMs
            sslParameters = SSLParameters().apply { endpointIdentificationAlgorithm = "HTTPS" }
            startHandshake()
        }
    }

    private fun sanitizeAddr(addr: String): String =
        addr.trim().replace("\r", "").replace("\n", "").replace("<", "").replace(">", "")
}
