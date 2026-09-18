// Render exact upstream string constants with their native template runtimes.
// Source files are inputs, not copied or modified message prose.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"os"
	"strconv"
	"strings"

	"github.com/valyala/fasttemplate"
)

type request struct {
	Engine      string            `json:"engine"`
	Source      string            `json:"source"`
	Layout      string            `json:"layout"`
	Content     string            `json:"content"`
	SubjectFile string            `json:"subject_file"`
	BodyFile    string            `json:"body_file"`
	Name        string            `json:"name"`
	Data        map[string]string `json:"data"`
}

type response struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
	HTML    string `json:"html"`
	Error   string `json:"error,omitempty"`
}

type declarations map[string]ast.Expr

func parseDeclarations(path string) (declarations, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, err
	}
	result := declarations{}
	for _, declaration := range f.Decls {
		group, ok := declaration.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range group.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for index, name := range value.Names {
				if index < len(value.Values) {
					result[name.Name] = value.Values[index]
				}
			}
		}
	}
	return result, nil
}

func (d declarations) text(expr ast.Expr, depth int) (string, error) {
	if depth > 32 {
		return "", fmt.Errorf("constant reference depth exceeded")
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			break
		}
		return strconv.Unquote(e.Value)
	case *ast.Ident:
		return d.text(d[e.Name], depth+1)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			break
		}
		left, err := d.text(e.X, depth+1)
		if err != nil {
			return "", err
		}
		right, err := d.text(e.Y, depth+1)
		return left + right, err
	}
	return "", fmt.Errorf("unsupported source constant expression %T", expr)
}

func (d declarations) fields(name string) (map[string]string, error) {
	expr := d[name]
	if unary, ok := expr.(*ast.UnaryExpr); ok && unary.Op == token.AND {
		expr = unary.X
	}
	object, ok := expr.(*ast.CompositeLit)
	if !ok {
		return nil, fmt.Errorf("missing source object %s", name)
	}
	result := map[string]string{}
	for _, field := range object.Elts {
		pair, ok := field.(*ast.KeyValueExpr)
		if !ok {
			return nil, fmt.Errorf("source object is not keyed")
		}
		key, ok := pair.Key.(*ast.Ident)
		if !ok {
			return nil, fmt.Errorf("source field is not an identifier")
		}
		value, err := d.text(pair.Value, 0)
		if err != nil {
			return nil, err
		}
		result[key.Name] = value
	}
	return result, nil
}

func execute(data any, contents ...string) (string, error) {
	t := template.New("inline_template")
	var err error
	for _, content := range contents {
		t, err = t.Parse(content)
		if err != nil {
			return "", err
		}
	}
	var buffer bytes.Buffer
	err = t.Execute(&buffer, data)
	return buffer.String(), err
}

func render(r request) (response, error) {
	if r.Engine == "nhost" {
		subject, err := os.ReadFile(r.SubjectFile)
		if err != nil {
			return response{}, err
		}
		body, err := os.ReadFile(r.BodyFile)
		if err != nil {
			return response{}, err
		}
		values := map[string]any{}
		for key, value := range r.Data {
			values[key] = value
		}
		subjectTemplate, err := fasttemplate.NewTemplate(string(subject), "${", "}")
		if err != nil {
			return response{}, err
		}
		bodyTemplate, err := fasttemplate.NewTemplate(string(body), "${", "}")
		if err != nil {
			return response{}, err
		}
		cleanSubject := strings.NewReplacer("\r", "", "\n", "").Replace(subjectTemplate.ExecuteString(values))
		return response{Subject: cleanSubject, HTML: bodyTemplate.ExecuteString(values)}, nil
	}
	d, err := parseDeclarations(r.Source)
	if err != nil {
		return response{}, err
	}
	if r.Engine == "supabase" {
		subjects, err := d.fields("defaultTemplateSubjects")
		if err != nil {
			return response{}, err
		}
		bodies, err := d.fields("defaultTemplateBodies")
		if err != nil {
			return response{}, err
		}
		if _, ok := subjects[r.Name]; !ok {
			return response{}, fmt.Errorf("missing selected source subject")
		}
		if _, ok := bodies[r.Name]; !ok {
			return response{}, fmt.Errorf("missing selected source body")
		}
		subject, err := execute(r.Data, subjects[r.Name])
		if err != nil {
			return response{}, err
		}
		body, err := execute(r.Data, bodies[r.Name])
		return response{Subject: subject, HTML: body}, err
	}
	if r.Engine != "pocketbase" {
		return response{}, fmt.Errorf("unknown renderer")
	}
	fields, err := d.fields(r.Name)
	if err != nil {
		return response{}, err
	}
	subject, body := fields["Subject"], fields["Body"]
	for key, value := range r.Data {
		subject = strings.ReplaceAll(subject, key, value)
		body = strings.ReplaceAll(body, key, value)
	}
	layout, err := parseDeclarations(r.Layout)
	if err != nil {
		return response{}, err
	}
	content, err := parseDeclarations(r.Content)
	if err != nil {
		return response{}, err
	}
	layoutText, err := layout.text(layout["Layout"], 0)
	if err != nil {
		return response{}, err
	}
	contentText, err := content.text(content["HTMLBody"], 0)
	if err != nil {
		return response{}, err
	}
	// Upstream explicitly trusts its resolved HTML body as template.HTML.
	rendered, err := execute(struct{ HTMLContent template.HTML }{template.HTML(body)}, layoutText, contentText)
	return response{Subject: subject, HTML: rendered}, err
}

func main() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	encoder := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		var r request
		if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
			_ = encoder.Encode(response{Error: "invalid request"})
			continue
		}
		result, err := render(r)
		if err != nil {
			result = response{Error: err.Error()}
		}
		if err := encoder.Encode(result); err != nil {
			os.Exit(1)
		}
	}
	if scanner.Err() != nil {
		os.Exit(1)
	}
}
