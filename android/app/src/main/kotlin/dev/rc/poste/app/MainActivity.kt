package dev.rc.poste.app

import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.os.Looper
import android.os.SystemClock
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.core.splashscreen.SplashScreen.Companion.installSplashScreen
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewmodel.initializer
import androidx.lifecycle.viewmodel.viewModelFactory
import dev.rc.poste.app.ui.PosteNavHost
import dev.rc.poste.app.ui.reader.EmailWebViewPool
import dev.rc.poste.data.PosteGraph
import dev.rc.poste.design.PaletteCrossfade
import dev.rc.poste.design.PostePalette
import dev.rc.poste.design.PosteTheme
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking

data class MailtoTarget(
    val to: String,
    val subject: String = "",
    val body: String = "",
)

class MainActivity : ComponentActivity() {
    val mailtoTarget = MutableStateFlow<MailtoTarget?>(null)

    private val viewModel: PosteViewModel by lazy {
        ViewModelProvider(
            this,
            viewModelFactory { initializer { PosteViewModel(PosteGraph.repository, applicationContext) } },
        )[PosteViewModel::class.java]
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        val splashUntil = SystemClock.uptimeMillis() + SPLASH_MAX_MS
        installSplashScreen().apply {
            setKeepOnScreenCondition { !viewModel.syncState.value.initialized && SystemClock.uptimeMillis() < splashUntil }
            setOnExitAnimationListener { it.remove() }
        }
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.dark(Color.TRANSPARENT),
        )
        super.onCreate(savedInstanceState)
        if (savedInstanceState == null) handleIntent(intent)

        // Pre-warm Chromium + 1 recycled email WebView once Frame 1 is idle so the very first
        // email tap opens instantaneously without the 400-700ms cold WebView constructor stall!
        Looper.myQueue().addIdleHandler {
            EmailWebViewPool.prewarm(applicationContext)
            false
        }

        val initialPaletteId = runBlocking { PosteGraph.preferences.preferences.first().paletteId }
        setContent {
            val prefs by PosteGraph.preferences.preferences.collectAsState(
                initial = dev.rc.poste.core.model.AppPreferences(paletteId = initialPaletteId),
            )
            val palette = PostePalette.of(prefs.paletteId)
            LaunchedEffect(palette) {
                splashScreen.setSplashScreenTheme(splashTheme(palette))
            }
            PaletteCrossfade(palette) { shown ->
                PosteTheme(palette = shown) {
                    PosteNavHost(viewModel = viewModel, mailtoTarget = mailtoTarget)
                }
            }
        }
    }

    override fun onStart() {
        super.onStart()
        PosteGraph.repository.googleOAuth.setAppForeground(true)
        viewModel.syncForeground()
    }

    override fun onResume() {
        super.onResume()
        PosteGraph.repository.googleOAuth.setAppForeground(true)
    }

    override fun onStop() {
        PosteGraph.repository.googleOAuth.setAppForeground(false)
        super.onStop()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        PosteGraph.repository.googleOAuth.setAppForeground(true)
        handleIntent(intent)
    }

    private fun handleIntent(intent: Intent?) {
        val data: Uri = intent?.data ?: return
        if (data.scheme.equals("mailto", ignoreCase = true)) {
            val raw = data.schemeSpecificPart.orEmpty()
            val to = raw.substringBefore('?').trim()
            val query = raw.substringAfter('?', "")
            val params = query.split('&').mapNotNull { part ->
                val eq = part.indexOf('=')
                if (eq > 0) Uri.decode(part.substring(0, eq)).lowercase() to Uri.decode(part.substring(eq + 1)) else null
            }.toMap()
            if (to.isNotBlank() || params.isNotEmpty()) {
                mailtoTarget.value = MailtoTarget(
                    to = to,
                    subject = params["subject"].orEmpty(),
                    body = params["body"].orEmpty(),
                )
            }
        }
    }

    companion object {
        private const val SPLASH_MAX_MS = 1_500L

        private fun splashTheme(palette: PostePalette): Int = when (palette) {
            PostePalette.CatppuccinMocha -> R.style.Theme_Poste_Starting
            PostePalette.Poste -> R.style.Theme_Poste_Starting_Poste
            PostePalette.TokyoNight -> R.style.Theme_Poste_Starting_TokyoNight
            PostePalette.Dracula -> R.style.Theme_Poste_Starting_Dracula
        }
    }
}
