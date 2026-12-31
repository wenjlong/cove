package coveui

import (
	"fmt"
	"strings"
	"testing"

	"cove/internal/components"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestLucideIconsUseSupportedSVG(t *testing.T) {
	entries, err := iconAssets.ReadDir("lucide")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".svg")
		if !ok {
			continue
		}
		icon := loadSVG("lucide/" + name)
		if w, h := icon.Size(); w != 24 || h != 24 {
			t.Errorf("%s: expected 24×24, got %g×%g", name, w, h)
		}
		if unsupported := icon.Unsupported(); len(unsupported) > 0 {
			t.Errorf("%s: unsupported SVG features: %v", name, unsupported)
		}
	}
}

func TestBrandIconsUseSupportedSVG(t *testing.T) {
	brands := map[string]*ui.SVG{
		"cove":      icons.logo,
		"cove-mono": icons.logoMono,
		"gemini":    icons.gemini,
	}
	for _, model := range availableModels {
		brands[string(model.Provider)] = providerIcon(model.Provider)
	}
	for name, svg := range brands {
		if svg == nil {
			t.Fatalf("brand icon %q is nil", name)
		}
		if unsupported := svg.Unsupported(); len(unsupported) > 0 {
			t.Fatalf("brand icon %q uses unsupported SVG features: %v", name, unsupported)
		}
	}
}

func TestProviderBrandColors(t *testing.T) {
	for _, dark := range []bool{false, true} {
		pal := components.NewPalette(dark)
		colors := map[Provider]style.Color{
			ProviderCodex:   style.Hex("#7A9DFF"), // Center stop of the gradient.
			ProviderDSH:     style.Hex("#4D6BFE"),
			ProviderCopilot: style.Hex("#8534F3"),
			ProviderQwen:    style.Hex("#082DFF"),
			ProviderKiro:    style.Hex("#9046FF"),
			ProviderCline:   style.Hex("#323B43"),
		}
		if dark {
			colors[ProviderCline] = pal.Text
			colors[ProviderCopilot] = style.Hex("#A467F6")
			colors[ProviderQwen] = style.Hex("#4662FF")
		}
		for p, want := range colors {
			t.Run(fmt.Sprintf("%s/dark=%t", p, dark), func(t *testing.T) {
				bg := style.Hex("#163B2B")
				tester := ui.NewTester(func() {
					ui.Current().SetTheme(components.UITheme(pal))
					ui.Box().Style(style.Background(bg), style.Width(22), style.Height(22)).Children(func() {
						renderProviderIcon(p, 22, pal)
					})
				}, 22, 22)
				img := tester.Image()
				switch p {
				case ProviderCodex, ProviderQwen, ProviderCopilot:
					if c := img.RGBAAt(2, 2); c.R != bg.R || c.G != bg.G || c.B != bg.B {
						t.Error("expected the row background to show through around the mark")
					}
				}
				// A gradient stop may lie between adjacent pixels at UI sizes.
				near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 10 }
				for y := range img.Bounds().Dy() {
					for x := range img.Bounds().Dx() {
						c := img.RGBAAt(x, y)
						if c.A == 255 && near(c.R, want.R) && near(c.G, want.G) && near(c.B, want.B) {
							return
						}
					}
				}
				t.Errorf("missing brand color #%02x%02x%02x", want.R, want.G, want.B)
			})
		}
	}
}

func TestAgentsUseDistinctBrandIcons(t *testing.T) {
	seen := make(map[*ui.SVG]Provider)
	pal := components.NewPalette(false)
	for _, model := range availableModels {
		p := model.Provider
		t.Run(string(p), func(t *testing.T) {
			icon := providerIcon(p)
			if icon == nil || icon == icons.terminal {
				t.Error("agent has no brand icon")
			}
			if other, exists := seen[icon]; exists {
				t.Errorf("agent shares its icon with %s", other)
			}
			seen[icon] = p
			if modelIcon, _ := modelIconAndColor(string(p), pal); modelIcon != icon {
				t.Error("default model uses a different icon from its agent")
			}
		})
	}
}
