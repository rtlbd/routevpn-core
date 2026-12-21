//go:build load

package fleet_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// report collects the results as a Markdown table (section, measure,
// value) and the query plans; it is printed when the test ends, also when
// it failed part-way, so a partial run is reported as such.
type report struct {
	mu    sync.Mutex
	rows  [][3]string
	plans []string
	done  bool
}

func (r *report) add(section, measure, format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, [3]string{section, measure, fmt.Sprintf(format, args...)})
}

func (r *report) plan(title, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plans = append(r.plans, "### "+title+"\n\n```\n"+strings.TrimRight(text, "\n")+"\n```\n")
}

func (r *report) finish() {
	r.mu.Lock()
	r.done = true
	r.mu.Unlock()
}

func (r *report) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	if !r.done {
		b.WriteString("**Partial results: the run did not complete.**\n\n")
	}
	b.WriteString("| Section | Measure | Value |\n|---|---|---|\n")
	for _, row := range r.rows {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", row[0], row[1], row[2])
	}
	if len(r.plans) > 0 {
		b.WriteString("\n## Query plans\n\n")
		b.WriteString(strings.Join(r.plans, "\n"))
	}
	return b.String()
}

// print logs the report and writes it to out (FLEET_LOAD_OUT) if set.
func (r *report) print(t *testing.T, out string) {
	text := r.String()
	t.Log("fleet load test results\n" + text)
	if out != "" {
		if err := os.WriteFile(out, []byte(text), 0o600); err != nil {
			t.Errorf("write %s: %v", out, err)
		}
	}
}

func secs(d time.Duration) string { return fmt.Sprintf("%.2f s", d.Seconds()) }

func millis(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000) }

// dist formats min / median / p95 / max of ds.
func dist(ds []time.Duration, f func(time.Duration) string) string {
	if len(ds) == 0 {
		return "n/a"
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	q := func(p float64) time.Duration { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return fmt.Sprintf("min %s, median %s, p95 %s, max %s (n=%d)", f(s[0]), f(q(0.5)), f(q(0.95)), f(s[len(s)-1]), len(s))
}

func mib(b int64) string { return fmt.Sprintf("%.2f MiB", float64(b)/(1<<20)) }

// count formats n with thousands separators.
func count(n int64) string {
	s := fmt.Sprint(n)
	if n < 0 {
		return "-" + count(-n)
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}
