package datapack

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Stale tells whether a package may lag behind its source (launchpad docs/platform/gears.md section 3.3): its
// version is the date its sources were retrieved, and a source that publishes every Updates (an ISO 8601
// duration of years, months, weeks and days, P1Y or P3M) has likely published again once that period has
// passed since. A package without Updates, a source that does not publish on a schedule, is never stale.
func Stale(version, updates string, on time.Time) (bool, error) {
	if updates == "" {
		return false, nil
	}
	y, m, d, err := period(updates)
	if err != nil {
		return false, err
	}
	retrieved, err := versionDate(version)
	if err != nil {
		return false, err
	}
	return !on.Before(retrieved.AddDate(y, m, d)), nil
}

func (p *Pack) Stale(on time.Time) bool {
	s, _ := Stale(p.Meta.Version, p.Meta.Updates, on)
	return s
}

func (d Published) Stale(on time.Time) bool {
	s, _ := Stale(d.Version, d.Updates, on)
	return s
}

func period(s string) (years, months, days int, err error) {
	bad := fmt.Errorf("update period %q is not an ISO 8601 duration of years, months, weeks and days (P1Y, P3M)", s)
	rest, ok := strings.CutPrefix(s, "P")
	if !ok || rest == "" {
		return 0, 0, 0, bad
	}
	var n [4]int
	next := 0
	for rest != "" {
		i := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
		if i <= 0 {
			return 0, 0, 0, bad
		}
		unit := strings.IndexByte("YMWD", rest[i])
		if unit < next {
			return 0, 0, 0, bad
		}
		v, err := strconv.Atoi(rest[:i])
		if err != nil {
			return 0, 0, 0, bad
		}
		n[unit], next, rest = v, unit+1, rest[i+1:]
	}
	if n == [4]int{} {
		return 0, 0, 0, fmt.Errorf("update period %q is zero", s)
	}
	return n[0], n[1], 7*n[2] + n[3], nil
}

// versionDate reads the retrieval date of a version, 2026.12.06 or 2026.12.06.<n>.
func versionDate(v string) (time.Time, error) {
	day, n, more := v, "", false
	if len(v) > len("2026.12.06") {
		day, n, more = v[:len("2026.12.06")], v[len("2026.12.06"):], true
	}
	t, err := time.Parse("2006.01.02", day)
	if more {
		_, nerr := strconv.Atoi(strings.TrimPrefix(n, "."))
		if !strings.HasPrefix(n, ".") || nerr != nil {
			err = errors.New("not a same-day number")
		}
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("version %q is not a retrieval date (2026.12.06 or 2026.12.06.2): only such versions have an update period", v)
	}
	return t, nil
}

func checkUpdates(version, updates, covers string) error {
	if covers != "" {
		if _, err := time.Parse(time.DateOnly, covers); err != nil {
			return fmt.Errorf("covers %q is not a date (2026-12-31)", covers)
		}
	}
	_, err := Stale(version, updates, time.Time{})
	return err
}
