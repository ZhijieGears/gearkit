package datapack

import (
	"fmt"
	"strings"
)

// A table whose content differs by country or language is released as one package per unit
// (launchpad docs/platform/gears.md section 3.3): <table>-country-<CC> (ISO 3166-1 alpha-2),
// <table>-lang-<language> (BCP 47) and <table>-common, all under the tag data/<table>/<version>.
const (
	CountryUnit = "country-"
	LangUnit    = "lang-"
	CommonUnit  = "common"
)

func CountryPackage(table, cc string) string { return table + "-" + CountryUnit + cc }

func LangPackage(table, lang string) string { return table + "-" + LangUnit + lang }

func CommonPackage(table string) string { return table + "-" + CommonUnit }

func CheckUnit(unit string) error {
	if !validUnit(unit) {
		return fmt.Errorf("unit %q is not country-<CC>, lang-<language> or common", unit)
	}
	return nil
}

func validUnit(unit string) bool {
	if cc, ok := strings.CutPrefix(unit, CountryUnit); ok {
		return len(cc) == 2 && all(cc, 'A', 'Z')
	}
	if lang, ok := strings.CutPrefix(unit, LangUnit); ok {
		parts := strings.Split(lang, "-")
		if len(parts[0]) < 2 || len(parts[0]) > 3 || !all(parts[0], 'a', 'z') {
			return false
		}
		for _, p := range parts[1:] {
			if len(p) < 1 || len(p) > 8 || strings.ContainsFunc(p, func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
			}) {
				return false
			}
		}
		return true
	}
	return unit == CommonUnit
}

func all(s string, lo, hi rune) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < lo || r > hi })
}

func OfTable(name, table string) bool {
	unit, ok := strings.CutPrefix(name, table+"-")
	return name == table || ok && validUnit(unit)
}
