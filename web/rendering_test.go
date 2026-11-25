package web

import (
	"testing"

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
