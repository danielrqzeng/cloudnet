package mgr

import (
	"fmt"
	"net/http"
	"time"
	_ "time/tzdata"
)

const defaultTimezone = "Asia/Shanghai"

func loadTimezone(name string) (*time.Location, error) {
	if name == "" {
		return nil, fmt.Errorf("timezone is empty")
	}
	return time.LoadLocation(name)
}

// timezoneFromName resolves an explicit API timezone name, then the mgr_tz
// cookie, then the default timezone.
func timezoneFromName(r *http.Request, name string) (*time.Location, string) {
	candidates := []string{name}
	if c, err := r.Cookie("mgr_tz"); err == nil {
		candidates = append(candidates, c.Value)
	}
	for _, n := range candidates {
		if n == "" {
			continue
		}
		if loc, err := loadTimezone(n); err == nil {
			return loc, n
		}
	}
	loc, _ := loadTimezone(defaultTimezone)
	return loc, defaultTimezone
}

func timezoneFromRequest(r *http.Request) (*time.Location, string) {
	return timezoneFromName(r, r.URL.Query().Get("tz"))
}

func timezoneCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{Name: "mgr_tz", Value: name, Path: "/", HttpOnly: false, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 60 * 60})
}
