package main

import (
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSource(t *testing.T, files map[string]string) (sourceDir, outputDir string) {
	t.Helper()

	dir := t.TempDir()
	sourceDir, outputDir = filepath.Join(dir, "static"), filepath.Join(dir, "dist")
	for name, content := range files {
		path := filepath.Join(sourceDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sourceDir, outputDir
}

// readBuilt returns the manifest and a function that reads a built file by its original name.
func readBuilt(t *testing.T, outputDir string) (map[string]string, func(name string) string) {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(outputDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest AssetManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}

	return manifest.Assets, func(name string) string {
		content, err := os.ReadFile(filepath.Join(outputDir, manifest.Assets[name]))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
}

func TestBuild(t *testing.T) {
	t.Parallel()

	const (
		font      = "wOF2\x00\xff not a script {{{"
		vendorJS  = "/*! Banner */\nvar  a  =  1;\n//# sourceMappingURL=lib.min.js.map"
		vendorCSS = `/*! Banner */@font-face{src:url(../webfonts/icons.woff2) format("woff2"),url('../webfonts/icons.woff2?v=1#x')}` +
			`.a{background:url("data:image/svg+xml,%3csvg xmlns='http://www.w3.org/2000/svg'/%3e")}.b{fill:url(#c)}`
	)

	sourceDir, outputDir := writeSource(t, map[string]string{
		"js/main.js":                  "var  a  =  1;\n",
		"css/main.css":                "a  {  color : red;  }\n",
		"vendor/js/lib.min.js":        vendorJS,
		"vendor/css/lib.min.css":      vendorCSS,
		"vendor/webfonts/icons.woff2": font,
		"vendor/LICENSE.txt":          "Some  licence\n",
	})
	if err := build(sourceDir, outputDir); err != nil {
		t.Fatalf("build failed: %v", err)
	}

	manifest, built := readBuilt(t, outputDir)
	if len(manifest) != 6 {
		t.Errorf("expected 6 assets in the manifest, got %v", manifest)
	}

	fontURL := "../webfonts/" + filepath.Base(manifest["vendor/webfonts/icons.woff2"])
	wantCSS := strings.NewReplacer(
		`url(../webfonts/icons.woff2)`, `url("`+fontURL+`")`,
		`url('../webfonts/icons.woff2?v=1#x')`, `url("`+fontURL+`?v=1#x")`,
	).Replace(vendorCSS)

	for name, want := range map[string]string{
		"js/main.js":                  "var a=1",
		"css/main.css":                "a{color:red}",
		"vendor/js/lib.min.js":        vendorJS,
		"vendor/css/lib.min.css":      wantCSS,
		"vendor/webfonts/icons.woff2": font,
		"vendor/LICENSE.txt":          "Some  licence\n",
	} {
		if got := built(name); got != want {
			t.Errorf("%s: expected %q, got %q", name, want, got)
		}
	}
}

func TestBuild_FontChangeRenamesStylesheet(t *testing.T) {
	t.Parallel()

	names := make([]string, 0, 2)
	for _, font := range []string{"one", "two"} {
		sourceDir, outputDir := writeSource(t, map[string]string{
			"a.css":      "a{src:url(font.woff2)}",
			"font.woff2": font,
		})
		if err := build(sourceDir, outputDir); err != nil {
			t.Fatalf("build failed: %v", err)
		}
		manifest, _ := readBuilt(t, outputDir)
		names = append(names, manifest["a.css"])
	}

	if names[0] == names[1] {
		t.Errorf("expected the stylesheet name to change with the font, got %s twice", names[0])
	}
}

func TestBuild_MissingReference(t *testing.T) {
	t.Parallel()

	sourceDir, outputDir := writeSource(t, map[string]string{"a.css": "a{src:url(gone.woff2)}"})
	err := build(sourceDir, outputDir)
	if err == nil || !strings.Contains(err.Error(), "gone.woff2") {
		t.Fatalf("expected an error naming the missing file, got %v", err)
	}
}

// The htmx, Bootstrap and Popper hashes are the integrity values published for the official CDN copies. Google publishes
// none for its fonts, so those were computed from the files that Google Fonts served: Inter v21 and Bebas Neue v16.
func TestVendoredFilesMatchUpstream(t *testing.T) {
	t.Parallel()

	outputDir := filepath.Join(t.TempDir(), "dist")
	if err := build(filepath.Join("..", "..", "ui", "static"), outputDir); err != nil {
		t.Fatalf("build failed: %v", err)
	}

	_, built := readBuilt(t, outputDir)
	for name, want := range map[string]string{
		"vendor/bootstrap-5.3.2/css/bootstrap.min.css":              "T3c6CoIi6uLrA9TneNEoa7RxnatzjcDSCmG1MXxSR1GAsXEV/Dwwykc2MPK8M2HN",
		"vendor/bootstrap-5.3.2/js/bootstrap.min.js":                "BBtl+eGJRgqQAUMxJ7pMwbEyER4l1g+O15P+16Ep7Q9Q+zqX6gSbd85u4mG4QzX+",
		"vendor/popper-2.11.8/js/popper.min.js":                     "I7E8VVD/ismYTF4hNIPjVp/Zjvgyol6VFvRkX/vR+Vc4jQkC+hVqc2pM8ODewa9r",
		"vendor/htmx-1.9.9/js/htmx.min.js":                          "QFjmbokDn2DjBjq+fM+8LUIVrAgqcNW2s0PjAxHETgRn9l4fvX31ZxDxvwQnyMOX",
		"vendor/bebas-neue-v16/webfonts/bebas-neue-latin-ext.woff2": "pqwBU0I8wUN+D4PZCRXEwAGFn/huiiDPuy+SS6Zt8q4Po5u22lLdiBPsn8mh3gRO",
		"vendor/bebas-neue-v16/webfonts/bebas-neue-latin.woff2":     "b+StwaTPUPkp+97VUH3MDtawSzG39Ss/6BXRtVgKu7rKIbxUlqzJHI0vzTX+Cu+U",
		"vendor/inter-v21/webfonts/inter-cyrillic-ext.woff2":        "OXM/Xjb22K61h0wWkfNccrtEleo6VIqlK0hAf5SuNME1Tn2K9KUkeiLOGyvmyYxn",
		"vendor/inter-v21/webfonts/inter-cyrillic.woff2":            "ey/S7WIG+x82fOFYHcAuqAfBcBjhqjTrfbxks087n3yDPozDhBlBc2h8Ebwsr+UN",
		"vendor/inter-v21/webfonts/inter-greek-ext.woff2":           "f4SnQiALwZK5EeKi4zpm8cK5GumyO+DxT5uvg5bnNX4lcJxrRANwKQmMQ2NbyLkP",
		"vendor/inter-v21/webfonts/inter-greek.woff2":               "5b61drjpUKWsdd2BbpJLfZDPl80GtgFYi/+Ht+qXooXEg3JPOqBeefUHjaLPyTzF",
		"vendor/inter-v21/webfonts/inter-latin-ext.woff2":           "6r8u/M/F7GUyqe5a3AR9smDKjYYvJLTE7uGp3eyIEYH+qqGlzTdOaq1cXnP0xyx9",
		"vendor/inter-v21/webfonts/inter-latin.woff2":               "Kk3FgfRrXbnPtj3Z8EbigYN9Oe1+Iy9XvQp9csaENKG8bFpMXfXjH49VB7rkRjCk",
		"vendor/inter-v21/webfonts/inter-vietnamese.woff2":          "CFLG0T7qV1LKO+ZUUYWetdvKhKMHfB1EAA2I5RvuSRzKicBD+9DlwFhF8RpMo/AR",
	} {
		sum := sha512.Sum384([]byte(built(name)))
		if got := base64.StdEncoding.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: expected sha384-%s, got sha384-%s", name, want, got)
		}
	}
}
