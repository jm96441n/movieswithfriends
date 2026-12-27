package web

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jm96441n/movieswithfriends/ui"
)

func TestInitTemplateCacheParsesAllTemplates(t *testing.T) {
	t.Parallel()

	rr := &Renderer{}
	if err := rr.initTemplateCache(ui.TemplateFS); err != nil {
		t.Fatalf("failed to build template cache: %v", err)
	}
	if len(rr.templateCache) == 0 {
		t.Fatal("expected template cache to be populated")
	}
}

func TestInitTemplateCacheReturnsErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]func(t *testing.T){
		"broken template": func(t *testing.T) {
			t.Parallel()

			filesystem := fstest.MapFS{
				"html/base.gohtml":         {Data: []byte(`{{ define "base" }}{{ end }}`)},
				"html/partials/nav.gohtml": {Data: []byte(`{{ define "nav" }}{{ end }}`)},
				"html/pages/broken.gohtml": {Data: []byte(`{{ if }}`)},
			}

			rr := &Renderer{}
			err := rr.initTemplateCache(filesystem)
			if err == nil {
				t.Fatal("expected an error for a template that does not parse")
			}
			if !strings.Contains(err.Error(), "html/pages/broken.gohtml") {
				t.Errorf("expected error to name the broken template, got: %v", err)
			}
			if rr.templateCache != nil {
				t.Error("expected no partial template cache to be kept")
			}
		},
		"missing template directory": func(t *testing.T) {
			t.Parallel()

			rr := &Renderer{}
			err := rr.initTemplateCache(fstest.MapFS{})
			if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("expected fs.ErrNotExist, got: %v", err)
			}
		},
	}

	for name, test := range tests {
		t.Run(name, test)
	}
}

func TestNewRendererReturnsTemplateErrors(t *testing.T) {
	t.Parallel()

	filesystem := fstest.MapFS{
		"html/base.gohtml":         {Data: []byte(`{{ define "base" }}{{ end }}`)},
		"html/partials/nav.gohtml": {Data: []byte(`{{ define "nav" }}{{ end }}`)},
		"html/pages/broken.gohtml": {Data: []byte(`{{ if }}`)},
	}

	renderer, err := newRenderer(filesystem, nil, nil, nil)
	if err == nil {
		t.Fatal("expected an error for a template that does not parse")
	}
	if !strings.Contains(err.Error(), "html/pages/broken.gohtml") {
		t.Errorf("expected error to name the broken template, got: %v", err)
	}
	if renderer != nil {
		t.Error("expected no renderer to be returned with the error")
	}
}
