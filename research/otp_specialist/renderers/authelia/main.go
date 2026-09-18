// Render the pinned Authelia template pair and extract original callsite strings.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	html "html/template"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	text "text/template"
)

type request struct {
	Root string            `json:"root"`
	Name string            `json:"name"`
	Data map[string]string `json:"data"`
}

func sourceFields(path, typeName string, wanted ...string) (map[string]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	for _, name := range wanted {
		result[name] = ""
	}
	matches := 0
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.CompositeLit)
		if !ok {
			return true
		}
		name := ""
		switch typ := literal.Type.(type) {
		case *ast.SelectorExpr:
			name = typ.Sel.Name
		case *ast.Ident:
			name = typ.Name
		}
		if name != typeName {
			return true
		}
		matches++
		for _, element := range literal.Elts {
			pair, ok := element.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := pair.Key.(*ast.Ident)
			if !ok {
				continue
			}
			if _, wanted := result[key.Name]; !wanted {
				continue
			}
			value, ok := pair.Value.(*ast.BasicLit)
			if !ok || value.Kind != token.STRING {
				continue
			}
			result[key.Name], _ = strconv.Unquote(value.Value)
		}
		return true
	})
	if matches != 1 {
		return nil, fmt.Errorf("missing or ambiguous native callsite")
	}
	for _, value := range result {
		if value == "" {
			return nil, fmt.Errorf("unsupported native string field")
		}
	}
	return result, nil
}

func render(r request) (map[string]string, error) {
	var subject string
	if r.Data == nil {
		r.Data = map[string]string{}
	}
	if r.Name == "IdentityVerificationOTC" {
		fields, err := sourceFields(filepath.Join(r.Root, "internal/handlers/handler_session_elevation.go"), "EmailIdentityVerificationOTCValues", "Title", "RevocationLinkText")
		if err != nil {
			return nil, err
		}
		for key, value := range fields {
			r.Data[key] = value
		}
		subject = fields["Title"]
	} else if r.Name == "IdentityVerificationJWT" {
		fields, err := sourceFields(filepath.Join(r.Root, "internal/handlers/handler_reset_password.go"), "IdentityVerificationStartArgs", "MailTitle", "MailButtonContent", "MailButtonRevokeContent")
		if err != nil {
			return nil, err
		}
		subject = fields["MailTitle"]
		r.Data["Title"], r.Data["LinkText"], r.Data["RevocationLinkText"] = subject, fields["MailButtonContent"], fields["MailButtonRevokeContent"]
	} else {
		return nil, fmt.Errorf("unsupported native selector")
	}
	configuration, err := sourceFields(filepath.Join(r.Root, "internal/configuration/schema/notifier.go"), "NotifierSMTP", "Subject")
	if err != nil {
		return nil, err
	}
	subject = strings.ReplaceAll(configuration["Subject"], "{title}", subject)
	stem := filepath.Join(r.Root, "internal/templates/embed/notification", r.Name)
	plainSource, err := os.ReadFile(stem + ".txt")
	if err != nil {
		return nil, err
	}
	htmlSource, err := os.ReadFile(stem + ".html")
	if err != nil {
		return nil, err
	}
	// Selected shipped templates use source fields only. Any unsupported helper
	// fails parsing; no approximation of Authelia's broad FuncMap is installed.
	plainTemplate, err := text.New(r.Name + ".txt").Parse(string(plainSource))
	if err != nil {
		return nil, err
	}
	htmlTemplate, err := html.New(r.Name + ".html").Parse(string(htmlSource))
	if err != nil {
		return nil, err
	}
	var plain, markup bytes.Buffer
	if err = plainTemplate.Execute(&plain, r.Data); err != nil {
		return nil, err
	}
	if err = htmlTemplate.Execute(&markup, r.Data); err != nil {
		return nil, err
	}
	return map[string]string{"subject": subject, "body": plain.String(), "html": markup.String()}, nil
}

func main() {
	var input request
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"error": "invalid request"})
		return
	}
	result, err := render(input)
	if err != nil {
		result = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
