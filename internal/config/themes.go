package config

import (
	"errors"
	"regexp"
	"slices"
)

type Theme struct {
	Base   string            `yaml:"base"`
	Colors map[string]string `yaml:"colors"`
}

var themeKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
var themeHex = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func builtInTheme(name string) bool {
	return name == "dracula" || name == "reviewhatch" || name == "alucard"
}

func (cfg Inbox) SelectedTheme() Theme {
	if theme, ok := cfg.Themes[cfg.Theme]; ok {
		return theme
	}
	return Theme{Base: cfg.Theme}
}

func (cfg Inbox) validateThemes() error {
	for name, theme := range cfg.Themes {
		if !themeKey.MatchString(name) || builtInTheme(name) {
			return errors.New("inbox.themes: expected a unique custom name of up to 48 lowercase letters, digits, and hyphens")
		}
		if !builtInTheme(theme.Base) {
			return errors.New("inbox.themes.base: expected dracula, reviewhatch, or alucard")
		}
		for color, value := range theme.Colors {
			if !slices.Contains([]string{
				"background", "foreground", "muted", "surface", "header", "sidebar", "raised",
				"accent", "accent_text", "selection", "warning", "error", "success",
				"comment", "keyword", "string", "number", "function", "type", "property",
				"operator", "punctuation", "tag",
			}, color) || !themeHex.MatchString(value) {
				return errors.New("inbox.themes.colors: expected a known palette key and a six-digit hex color")
			}
		}
	}
	if _, custom := cfg.Themes[cfg.Theme]; !custom && !builtInTheme(cfg.Theme) {
		return errors.New("inbox.theme: expected a built-in or configured custom theme name")
	}
	return nil
}
