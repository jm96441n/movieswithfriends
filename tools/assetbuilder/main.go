package main

import (
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tdewolff/minify/v2"
	"github.com/tdewolff/minify/v2/css"
	"github.com/tdewolff/minify/v2/js"
)

// AssetManifest stores the mapping between original and fingerprinted filenames
type AssetManifest struct {
	Assets map[string]string `json:"assets"`
}

func main() {
	wd, err := os.Getwd()
	if err != nil {
		log.Fatalf("failed to get working directory: %v", err)
	}
	uiPath := getUIPath(wd)

	// Configuration - could be moved to flags or config file
	if err := build(filepath.Join(uiPath, "static"), filepath.Join(uiPath, "dist")); err != nil {
		log.Fatal(err)
	}
}

// build writes a fingerprinted copy of every file in sourceDir to outputDir, along with a manifest.json that maps the
// original names to the fingerprinted ones.
func build(sourceDir, outputDir string) error {
	// remove dist directory to ensure the only fingerprinted files are the one we need
	if err := os.RemoveAll(outputDir); err != nil {
		return fmt.Errorf("failed to remove dist directory: %w", err)
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	// Stylesheets are built last because they refer to other assets by their fingerprinted names.
	var files, stylesheets []string
	err := filepath.WalkDir(sourceDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		relPath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return fmt.Errorf("failed to get relative path: %w", err)
		}

		if filepath.Ext(path) == ".css" {
			stylesheets = append(stylesheets, relPath)
		} else {
			files = append(files, relPath)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to list assets: %w", err)
	}

	manifest := AssetManifest{Assets: make(map[string]string)}
	for _, relPath := range append(files, stylesheets...) {
		fingerprintedName, err := buildAsset(sourceDir, outputDir, relPath, manifest.Assets)
		if err != nil {
			return fmt.Errorf("failed to process %s: %w", relPath, err)
		}

		manifest.Assets[relPath] = fingerprintedName
		log.Printf("Processed: %s -> %s", relPath, fingerprintedName)
	}

	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode manifest: %w", err)
	}

	manifestPath := filepath.Join(outputDir, "manifest.json")
	if err := os.WriteFile(manifestPath, append(encoded, '\n'), 0o644); err != nil {
		return fmt.Errorf("failed to write manifest: %w", err)
	}

	log.Printf("Asset manifest written to: %s", manifestPath)
	return nil
}

// buildAsset writes one asset to outputDir and returns its fingerprinted name. built holds the assets written so far.
func buildAsset(sourceDir, outputDir, relPath string, built map[string]string) (string, error) {
	content, err := os.ReadFile(filepath.Join(sourceDir, relPath))
	if err != nil {
		return "", err
	}

	if filepath.Ext(relPath) == ".css" {
		content, err = rewriteURLs(content, relPath, built)
		if err != nil {
			return "", err
		}
	}

	content, err = minifySource(relPath, content)
	if err != nil {
		return "", fmt.Errorf("failed to minify source: %w", err)
	}

	// The name covers the final content, because browsers keep a file for as long as its name stays the same.
	ext := filepath.Ext(relPath)
	fingerprintedName := fmt.Sprintf("%s-%s%s", strings.TrimSuffix(relPath, ext), fingerprint(content), ext)

	outputPath := filepath.Join(outputDir, fingerprintedName)
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return "", err
	}

	return fingerprintedName, os.WriteFile(outputPath, content, 0o644)
}

func fingerprint(content []byte) string {
	return fmt.Sprintf("%x", md5.Sum(content))[:8]
}

var cssURLRegex = regexp.MustCompile(`url\(\s*["']?([^"')]+)["']?\s*\)`)

// rewriteURLs points the relative url() references of a stylesheet at the fingerprinted files.
func rewriteURLs(source []byte, relPath string, built map[string]string) ([]byte, error) {
	var missing []string

	rewritten := cssURLRegex.ReplaceAllFunc(source, func(match []byte) []byte {
		ref := string(cssURLRegex.FindSubmatch(match)[1])
		if strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "#") || strings.Contains(ref, ":") {
			return match
		}

		// A query or fragment is not part of the file name.
		file, suffix := ref, ""
		if i := strings.IndexAny(ref, "?#"); i >= 0 {
			file, suffix = ref[:i], ref[i:]
		}

		fingerprintedName, ok := built[filepath.Join(filepath.Dir(relPath), file)]
		if !ok {
			missing = append(missing, ref)
			return match
		}

		return fmt.Appendf(nil, `url("%s%s")`, path.Join(path.Dir(file), path.Base(fingerprintedName)), suffix)
	})

	if len(missing) > 0 {
		return nil, fmt.Errorf("stylesheet refers to missing assets: %s", strings.Join(missing, ", "))
	}
	return rewritten, nil
}

// minifySource minifies scripts and stylesheets, vendored ones included. Files with .min in their name and other types,
// such as fonts, are kept as they are.
func minifySource(name string, source []byte) ([]byte, error) {
	ext := filepath.Ext(name)
	if strings.HasSuffix(strings.TrimSuffix(name, ext), ".min") {
		return source, nil
	}

	m := minify.New()
	m.AddFunc(".js", js.Minify)
	m.AddFunc(".css", css.Minify)

	minified, err := m.Bytes(ext, source)
	if errors.Is(err, minify.ErrNotExist) {
		return source, nil
	}
	return minified, err
}

// recurse up the current path until you hit the root of the module which is where the migrations are stored
func getUIPath(path string) string {
	_, err := os.Stat(filepath.Join(path, "go.mod"))

	if err == nil {
		return filepath.Join(path, "ui")
	}

	if path == "/" {
		panic("went too far!")
	}

	return getUIPath(filepath.Dir(path))
}
