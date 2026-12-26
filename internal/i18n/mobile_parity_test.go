package i18n

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var expectedMobileLocales = []string{
	"en",
	"zh-Hans",
	"zh-Hant",
	"ja",
	"ko",
	"es",
	"fr",
	"de",
}

func mobileLocaleFilename(tag string) string {
	return "cove-locale-" + tag + ".json"
}

func checkMobileCatalogParity(platform, dir string) ([]string, int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{fmt.Sprintf("[%s] locale directory %q: %v", platform, dir, err)}, 0
	}

	var errs []string
	expectedFiles := make(map[string]string, len(expectedMobileLocales))
	for _, tag := range expectedMobileLocales {
		expectedFiles[mobileLocaleFilename(tag)] = tag
	}

	present := make(map[string]bool, len(expectedMobileLocales))
	notAFile := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		if tag, ok := expectedFiles[name]; ok {
			if entry.IsDir() {
				notAFile[name] = true
				errs = append(errs, fmt.Sprintf("[%s] locale %s: expected file %s, found directory", platform, tag, name))
				continue
			}
			present[name] = true
			continue
		}
		if strings.HasSuffix(name, ".json") {
			errs = append(errs, fmt.Sprintf("[%s] unexpected extra locale catalog %s", platform, name))
		}
	}

	catalogs := make(map[string]map[string]string, len(expectedMobileLocales))
	for _, tag := range expectedMobileLocales {
		name := mobileLocaleFilename(tag)
		path := filepath.Join(dir, name)
		if !present[name] {
			if !notAFile[name] {
				errs = append(errs, fmt.Sprintf("[%s] locale %s: missing catalog file %s", platform, tag, path))
			}
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, fmt.Sprintf("[%s] locale %s: read %s: %v", platform, tag, name, err))
			continue
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			errs = append(errs, fmt.Sprintf("[%s] locale %s: unmarshal %s: %v", platform, tag, name, err))
			continue
		}
		if m == nil {
			errs = append(errs, fmt.Sprintf("[%s] locale %s: %s must contain a JSON object", platform, tag, name))
			continue
		}
		catalogs[tag] = m
	}

	en, ok := catalogs["en"]
	if !ok {
		return errs, 0
	}

	var enKeys []string
	for k := range en {
		if strings.HasPrefix(k, "@") {
			continue
		}
		enKeys = append(enKeys, k)
	}
	slices.Sort(enKeys)

	for _, k := range enKeys {
		if strings.TrimSpace(en[k]) == "" {
			errs = append(errs, fmt.Sprintf("[%s] locale en: key %q is empty or whitespace-only in %s", platform, k, mobileLocaleFilename("en")))
		}
	}

	for _, tag := range expectedMobileLocales {
		if tag == "en" {
			continue
		}
		got, ok := catalogs[tag]
		if !ok {
			continue
		}
		name := mobileLocaleFilename(tag)

		for _, k := range enKeys {
			val, exists := got[k]
			if !exists {
				errs = append(errs, fmt.Sprintf("[%s] locale %s: key %q present in %s but missing in %s", platform, tag, k, mobileLocaleFilename("en"), name))
				continue
			}
			if strings.TrimSpace(val) == "" {
				errs = append(errs, fmt.Sprintf("[%s] locale %s: key %q is empty or whitespace-only in %s", platform, tag, k, name))
				continue
			}
			enPh := extractPlaceholders(en[k])
			gotPh := extractPlaceholders(val)
			if !slices.Equal(enPh, gotPh) {
				errs = append(errs, fmt.Sprintf("[%s] locale %s: placeholder mismatch for key %q in %s: en=%v got=%v", platform, tag, k, name, enPh, gotPh))
			}
		}

		var extraKeys []string
		for k := range got {
			if strings.HasPrefix(k, "@") {
				continue
			}
			if _, exists := en[k]; !exists {
				extraKeys = append(extraKeys, k)
			}
		}
		slices.Sort(extraKeys)
		for _, k := range extraKeys {
			errs = append(errs, fmt.Sprintf("[%s] locale %s: extra key %q present in %s but missing in %s", platform, tag, k, name, mobileLocaleFilename("en")))
		}
	}

	return errs, len(enKeys)
}

func writeSyntheticMobileCatalogs(t *testing.T, dir string, mutate func(catalogs map[string]map[string]string)) {
	t.Helper()
	catalogs := make(map[string]map[string]string, len(expectedMobileLocales))
	for _, tag := range expectedMobileLocales {
		catalogs[tag] = map[string]string{
			"@meta":         "metadata for " + tag,
			"greeting":      "Hello {name}",
			"count.summary": "{user} has {count} items",
			"common.ok":     "OK",
		}
	}
	if mutate != nil {
		mutate(catalogs)
	}
	for tag, m := range catalogs {
		raw, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			t.Fatalf("marshal synthetic %s: %v", tag, err)
		}
		if err := os.WriteFile(filepath.Join(dir, mobileLocaleFilename(tag)), raw, 0o600); err != nil {
			t.Fatalf("write synthetic %s: %v", tag, err)
		}
	}
}

func TestMobileCatalogKeyAndPlaceholderParity(t *testing.T) {
	if !slices.Equal(Supported, expectedMobileLocales) {
		t.Fatalf("expectedMobileLocales=%v does not match Supported=%v", expectedMobileLocales, Supported)
	}

	targets := []struct {
		platform string
		dir      string
	}{
		{platform: "android", dir: filepath.Join("..", "..", "mobile", "android", "app", "src", "main", "assets", "locales")},
		{platform: "ios", dir: filepath.Join("..", "..", "mobile", "ios", "CoveMobile", "Resources", "Locales")},
	}

	for _, target := range targets {
		t.Run(target.platform, func(t *testing.T) {
			errs, keyCount := checkMobileCatalogParity(target.platform, target.dir)
			for _, msg := range errs {
				t.Error(msg)
			}
			if keyCount == 0 && len(errs) == 0 {
				t.Fatalf("[%s] loaded 0 keys from %s", target.platform, target.dir)
			}
			t.Logf("[%s] validated %d locales and %d non-metadata keys in %s", target.platform, len(expectedMobileLocales), keyCount, target.dir)
		})
	}
}

func TestMobileCatalogParityMissingDir(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	errs, _ := checkMobileCatalogParity("android", missingDir)
	if len(errs) == 0 {
		t.Fatalf("expected error for missing directory %q, got none", missingDir)
	}
	if !strings.Contains(errs[0], "android") {
		t.Errorf("expected error to mention platform %q, got: %s", "android", errs[0])
	}
}

func TestCheckMobileCatalogParitySynthetic(t *testing.T) {
	t.Run("valid pass with reordered placeholders and metadata keys", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			catalogs["en"]["@enOnly"] = ""
			catalogs["ja"]["@jaOnly"] = "   "
			catalogs["ja"]["count.summary"] = "{count} 件 ({user})"
			catalogs["zh-Hans"]["@note"] = "{ignored}"
		})
		errs, keyCount := checkMobileCatalogParity("ios", dir)
		if len(errs) != 0 {
			t.Fatalf("expected no errors, got: %v", errs)
		}
		if keyCount != 3 {
			t.Fatalf("expected 3 non-metadata keys, got %d", keyCount)
		}
	})

	t.Run("missing locale file", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			delete(catalogs, "de")
		})
		errs, _ := checkMobileCatalogParity("ios", dir)
		assertContainsAll(t, errs, "ios", "de", "missing catalog file")
	})

	t.Run("missing english catalog", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			delete(catalogs, "en")
		})
		errs, _ := checkMobileCatalogParity("android", dir)
		assertContainsAll(t, errs, "android", "en", "missing catalog file")
	})

	t.Run("unexpected extra locale file", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, nil)
		extraPath := filepath.Join(dir, "cove-locale-pt.json")
		if err := os.WriteFile(extraPath, []byte(`{"greeting":"Olá {name}"}`), 0o600); err != nil {
			t.Fatalf("write extra locale: %v", err)
		}
		errs, _ := checkMobileCatalogParity("android", dir)
		assertContainsAll(t, errs, "android", "cove-locale-pt.json")
	})

	t.Run("missing key", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			delete(catalogs["fr"], "greeting")
		})
		errs, _ := checkMobileCatalogParity("android", dir)
		assertContainsAll(t, errs, "android", "fr", "greeting", "missing")
	})

	t.Run("extra key", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			catalogs["es"]["orphan.key"] = "extra"
		})
		errs, _ := checkMobileCatalogParity("ios", dir)
		assertContainsAll(t, errs, "ios", "es", "orphan.key", "extra key")
	})

	t.Run("blank and whitespace-only values", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			catalogs["en"]["common.ok"] = "   "
			catalogs["ko"]["greeting"] = "\t\n"
		})
		errs, _ := checkMobileCatalogParity("android", dir)
		assertContainsAll(t, errs, "android", "en", "common.ok", "empty or whitespace-only")
		assertContainsAll(t, errs, "android", "ko", "greeting", "empty or whitespace-only")
	})

	t.Run("mismatched placeholders report expected and actual sets", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, func(catalogs map[string]map[string]string) {
			catalogs["zh-Hant"]["count.summary"] = "{total} 項 ({user})"
		})
		errs, _ := checkMobileCatalogParity("ios", dir)
		assertContainsAll(t, errs, "ios", "zh-Hant", "count.summary", "en=[{count} {user}]", "got=[{total} {user}]")
	})

	t.Run("invalid json object", func(t *testing.T) {
		dir := t.TempDir()
		writeSyntheticMobileCatalogs(t, dir, nil)
		if err := os.WriteFile(filepath.Join(dir, mobileLocaleFilename("ja")), []byte(`null`), 0o600); err != nil {
			t.Fatalf("overwrite ja with null: %v", err)
		}
		errs, _ := checkMobileCatalogParity("android", dir)
		assertContainsAll(t, errs, "android", "ja", "JSON object")
	})
}

func assertContainsAll(t *testing.T, errs []string, needles ...string) {
	t.Helper()
	for _, msg := range errs {
		all := true
		for _, n := range needles {
			if !strings.Contains(msg, n) {
				all = false
				break
			}
		}
		if all {
			return
		}
	}
	t.Fatalf("expected an error containing all of %v, got: %v", needles, errs)
}
