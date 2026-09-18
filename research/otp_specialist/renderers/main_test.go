package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sourceFile(t *testing.T, name, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSupabaseOriginalConstantsUseNativeContextualEscaping(t *testing.T) {
	path := sourceFile(t, "source.go", "package fixture\nconst body = `<b>{{ .Token }}</b>`\nvar defaultTemplateSubjects = &Config{Check: `{{ .Token }}`}\nvar defaultTemplateBodies = &Config{Check: body}\n")
	r, err := render(request{Engine: "supabase", Source: path, Name: "Check", Data: map[string]string{"Token": "<test>"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Subject != "&lt;test&gt;" || r.HTML != "<b>&lt;test&gt;</b>" || r.Body != "" {
		t.Fatalf("unexpected escaping: %#v", r)
	}
	if _, err := render(request{Engine: "supabase", Source: path, Name: "Missing"}); err == nil {
		t.Fatal("missing selection accepted")
	}
}

func TestPocketBaseConcatenationSubstitutionAndTrustedHTMLLayout(t *testing.T) {
	source := sourceFile(t, "source.go", "package fixture\nconst Slot = `{OTP}`\nvar Message = EmailTemplate{Subject: `Notice`, Body: `<strong>` + Slot + `</strong>`}\n")
	layout := sourceFile(t, "layout.go", "package fixture\nconst Layout = `<main>{{template \"content\" .}}</main>`\n")
	content := sourceFile(t, "content.go", "package fixture\nconst HTMLBody = `{{define \"content\"}}{{.HTMLContent}}{{end}}`\n")
	r, err := render(request{Engine: "pocketbase", Source: source, Layout: layout, Content: content, Name: "Message", Data: map[string]string{"{OTP}": "sample"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Subject != "Notice" || r.HTML != "<main><strong>sample</strong></main>" {
		t.Fatalf("unexpected composition: %#v", r)
	}
}

func TestNhostDirectNonrecursiveInterpolationAndSubjectSanitizing(t *testing.T) {
	subject := sourceFile(t, "subject.txt", "Notice\r\n${ticket}\n")
	body := sourceFile(t, "body.html", "<p>${ticket}</p>${missing}")
	r, err := render(request{Engine: "nhost", SubjectFile: subject, BodyFile: body,
		Data: map[string]string{"ticket": "<test>${next}", "next": "must not replace"}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Subject != "Notice<test>${next}" || r.HTML != "<p><test>${next}</p>" {
		t.Fatalf("native substitution differs: %#v", r)
	}
	if _, err := render(request{Engine: "nhost", SubjectFile: subject, BodyFile: body + "-absent"}); err == nil {
		t.Fatal("missing family must not fall back")
	}
}

func TestUnsupportedGoExpressionFailsClosed(t *testing.T) {
	path := sourceFile(t, "source.go", "package fixture\nvar defaultTemplateSubjects = Config{Check: execute()}\nvar defaultTemplateBodies = Config{Check: `text`}\n")
	_, err := render(request{Engine: "supabase", Source: path, Name: "Check"})
	if err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("unexpected error: %v", err)
	}
}
