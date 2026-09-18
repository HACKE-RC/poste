package main

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSubjectsAndDistinctTextHTMLEscaping(t *testing.T) {
	root := t.TempDir()
	put(t, root, "internal/handlers/handler_session_elevation.go", "package fixture\nfunc send(){ _ = templates.EmailIdentityVerificationOTCValues{Title: `Source subject`, RevocationLinkText: `Source button`} }")
	put(t, root, "internal/configuration/schema/notifier.go", "package fixture\nvar Default = NotifierSMTP{Subject: `[Service] {title}`}\n")
	put(t, root, "internal/templates/embed/notification/IdentityVerificationOTC.txt", "{{.OneTimeCode}} {{.RevocationLinkText}}")
	put(t, root, "internal/templates/embed/notification/IdentityVerificationOTC.html", "<b>{{.OneTimeCode}}</b> {{.RevocationLinkText}}")
	result, err := render(request{Root: root, Name: "IdentityVerificationOTC", Data: map[string]string{"OneTimeCode": "<test>"}})
	if err != nil {
		t.Fatal(err)
	}
	if result["subject"] != "[Service] Source subject" || result["body"] != "<test> Source button" || result["html"] != "<b>&lt;test&gt;</b> Source button" {
		t.Fatalf("Native composition differs: %#v", result)
	}
}

func TestCallsiteMustBeUniqueAndLiteral(t *testing.T) {
	root := t.TempDir()
	put(t, root, "source.go", "package fixture\nvar X = Type{Subject: helper()}\n")
	if _, err := sourceFields(filepath.Join(root, "source.go"), "Type", "Subject"); err == nil {
		t.Fatal("nonliteral source accepted")
	}
	put(t, root, "source.go", "package fixture\nvar X = Type{Subject: `one`}\nvar Y = Type{Subject: `two`}\n")
	if _, err := sourceFields(filepath.Join(root, "source.go"), "Type", "Subject"); err == nil {
		t.Fatal("ambiguous source accepted")
	}
}
