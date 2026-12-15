package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/sturlabragason/fleet/internal/prefs"
	"github.com/sturlabragason/fleet/internal/theme"
)

// cmdTheme lists the themes, sets one, or writes the preview page. A set
// only writes [defaults] theme: the overview, the watcher and fleet web
// reload it live (ADR-201).
func cmdTheme(args []string) error {
	switch {
	case len(args) == 0:
		return listThemes(os.Stdout)
	case args[0] == "preview" && len(args) <= 2:
		return previewThemes(args[1:])
	case len(args) == 1 && (args[0] == prefs.StyleGhost || args[0] == prefs.StyleClassic):
		return setStyle(os.Stdout, args[0]) // fleet_admiral action=theme name=ghost (ADR-342)
	case len(args) == 1:
		return setTheme(os.Stdout, args[0])
	}
	return fmt.Errorf("usage: fleet theme [<name|number> | preview [file.html]]")
}

// configuredTheme is [defaults] theme, the default when unset.
func configuredTheme() (string, error) {
	p, err := prefs.Load()
	if err != nil {
		return "", fmt.Errorf("read config: %w", err)
	}
	if set := strings.ToLower(strings.TrimSpace(p.Theme())); set != "" {
		return set, nil
	}
	return theme.Default, nil
}

func listThemes(w io.Writer) error {
	set, err := configuredTheme()
	if err != nil {
		return err
	}
	for i, n := range theme.Names() {
		mark := " "
		if n == set {
			mark = "*"
		}
		pal, _ := theme.Get(n)
		fmt.Fprintf(w, "%s %2d  %-18s %s\n", mark, i+1, n, pal.Label)
	}
	return nil
}

// themeName resolves a name or a 1-based number from the list.
func themeName(arg string) (string, error) {
	names := theme.Names()
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(names) {
			return "", fmt.Errorf("no theme %d: pick 1-%d (fleet theme lists them)", n, len(names))
		}
		return names[n-1], nil
	}
	name := strings.ToLower(strings.TrimSpace(arg))
	if _, ok := theme.Get(name); !ok {
		return "", fmt.Errorf("unknown theme %q: pick one of %s", name, strings.Join(names, ", "))
	}
	return name, nil
}

func setTheme(w io.Writer, arg string) error {
	name, err := themeName(arg)
	if err != nil {
		return err
	}
	if err := prefs.SetTheme(name); err != nil {
		return fmt.Errorf("save theme: %w", err)
	}
	pal, _ := theme.Get(name)
	fmt.Fprintf(w, "theme set to %s (%s); a running fleet redraws within a few seconds\n", name, pal.Label)
	return nil
}

func previewThemes(args []string) error {
	set, err := configuredTheme()
	if err != nil {
		return err
	}
	page := theme.PreviewHTML(theme.Names(), set)
	if len(args) == 0 {
		if _, err := io.WriteString(os.Stdout, page); err != nil {
			return fmt.Errorf("write preview: %w", err)
		}
		return nil
	}
	if err := os.WriteFile(args[0], []byte(page), 0o644); err != nil {
		return fmt.Errorf("write preview: %w", err)
	}
	return nil
}
