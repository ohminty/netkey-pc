package daemon

import (
	"context"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Update checks: the service asks the hub which NetKey for Windows release this PC should run (GET /v1/release with
// track=pc; the hub applies the operator's golden release, or the newest one if this PC is a pilot). The app only
// shows a notice with a link to the release page: downloading and installing stays the user's job.

const (
	updateEvery = 6 * time.Hour
	updateFirst = time.Minute // after the service starts
	releasesURL = "https://github.com/ohminty/netkey-pc/releases"
)

// UpdateInfo is the last answer from the hub.
type UpdateInfo struct {
	Current    string  `json:"current"`
	Latest     string  `json:"latest"`
	URL        string  `json:"url"`
	Notes      string  `json:"notes"`
	Published  float64 `json:"published"`
	Required   bool    `json:"required"`
	Pilot      bool    `json:"pilot"`
	Prerelease bool    `json:"prerelease"`
	Available  bool    `json:"available"`
	Checked    string  `json:"checked"`
	Error      string  `json:"error"`
}

func (d *Daemon) updateLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(updateFirst):
	}
	for {
		d.checkUpdate(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(updateEvery):
		}
	}
}

func (d *Daemon) checkUpdate(ctx context.Context) UpdateInfo {
	u := UpdateInfo{Current: Version, Checked: time.Now().UTC().Format(time.RFC3339)}
	d.mu.Lock()
	prev := d.update
	d.mu.Unlock()
	var r struct {
		Latest     string  `json:"latest"`
		URL        string  `json:"url"`
		Notes      string  `json:"notes"`
		Published  float64 `json:"published"`
		Required   bool    `json:"required"`
		Pilot      bool    `json:"pilot"`
		Prerelease bool    `json:"prerelease"`
		Track      string  `json:"track"`
	}
	q := url.Values{"v": {Version}, "track": {"pc"}, "os": {"Windows"}, "arch": {runtime.GOARCH}}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := d.hub.Call(cctx, "GET", "/v1/release?"+q.Encode(), nil, &r)
	cancel()
	if err != nil {
		u = prev // keep what we knew
		u.Current, u.Checked, u.Error = Version, time.Now().UTC().Format(time.RFC3339), err.Error()
	} else if r.Track != "pc" {
		// a hub from before release tracks answers with the Pi's release: not ours
		u.Error = "the hub doesn't announce NetKey for Windows releases yet"
	} else if r.Latest != "" && parseVersion(r.Latest) != nil {
		u.Latest, u.Notes, u.Published = r.Latest, cleanNotes(r.Notes), r.Published
		u.Required, u.Pilot, u.Prerelease = r.Required, r.Pilot, r.Prerelease
		u.URL = releasesURL // the app opens only NetKey's own release pages
		if strings.HasPrefix(r.URL, releasesURL+"/") {
			u.URL = r.URL
		}
	}
	u.Available = u.Latest != "" && newerVersion(u.Latest, Version)
	u.Required = u.Required && u.Available
	if u.Available && (!prev.Available || prev.Latest != u.Latest) {
		d.logf("NetKey for Windows %s is available (this PC runs %s)", u.Latest, Version)
	}
	d.mu.Lock()
	d.update = u
	d.mu.Unlock()
	return u
}

func cleanNotes(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 2000 {
			break
		}
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseVersion reads "1.2.3" or "1.2.3-rc.1" (a leading v is allowed) into comparable parts; nil if it isn't one.
func parseVersion(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	core, pre, hasPre := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return nil
	}
	out := make([]int, 0, 5)
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		out = append(out, n)
	}
	if !hasPre {
		return append(out, 1, 0) // a release sorts above its pre-releases
	}
	if pre == "" {
		return nil
	}
	// pre-releases: compare the last number in them (rc.1 < rc.2); good enough for "rc.N" and "beta.N"
	n := 0
	for i := len(pre) - 1; i >= 0 && pre[i] >= '0' && pre[i] <= '9'; i-- {
		n = n + int(pre[i]-'0')*pow10(len(pre)-1-i)
	}
	return append(out, 0, n)
}

func pow10(n int) int {
	r := 1
	for ; n > 0; n-- {
		r *= 10
	}
	return r
}

func newerVersion(a, b string) bool {
	pa, pb := parseVersion(a), parseVersion(b)
	if pa == nil || pb == nil {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}
