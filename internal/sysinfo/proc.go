package sysinfo

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The readers below parse the files of /proc and os-release. They take
// the file's content, so tests feed them fixtures (testdata/).

// CPUTimes are the clock ticks of the aggregate "cpu" line of /proc/stat.
type CPUTimes struct {
	// Total is user + nice + system + idle + iowait + irq + softirq +
	// steal (guest time is already part of user and nice).
	Total uint64
	// Idle is idle + iowait.
	Idle uint64
}

// ParseStat reads the aggregate CPU times and the boot time (btime) from
// the content of /proc/stat.
func ParseStat(b []byte) (CPUTimes, time.Time, error) {
	var (
		cpu      CPUTimes
		booted   time.Time
		sawCPU   bool
		sawBtime bool
	)
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "cpu":
			if len(f) < 5 {
				return CPUTimes{}, time.Time{}, errors.New("sysinfo: /proc/stat: short cpu line")
			}
			for i, v := range f[1:min(len(f), 9)] {
				n, err := strconv.ParseUint(v, 10, 64)
				if err != nil {
					return CPUTimes{}, time.Time{}, fmt.Errorf("sysinfo: /proc/stat: cpu field %d: %w", i+1, err)
				}
				cpu.Total += n
				if i == 3 || i == 4 { // idle, iowait
					cpu.Idle += n
				}
			}
			sawCPU = true
		case "btime":
			if len(f) != 2 {
				return CPUTimes{}, time.Time{}, errors.New("sysinfo: /proc/stat: bad btime line")
			}
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || n <= 0 {
				return CPUTimes{}, time.Time{}, errors.New("sysinfo: /proc/stat: bad btime")
			}
			booted = time.Unix(n, 0).UTC()
			sawBtime = true
		}
	}
	if err := sc.Err(); err != nil {
		return CPUTimes{}, time.Time{}, fmt.Errorf("sysinfo: /proc/stat: %w", err)
	}
	if !sawCPU || !sawBtime {
		return CPUTimes{}, time.Time{}, errors.New("sysinfo: /proc/stat: no cpu or btime line")
	}
	return cpu, booted, nil
}

// BusyPercent is the busy share of all cores between two readings of
// /proc/stat, 0 to 100; 0 when no time passed.
func BusyPercent(before, after CPUTimes) float64 {
	if after.Total <= before.Total {
		return 0
	}
	total := after.Total - before.Total
	var idle uint64
	if after.Idle > before.Idle {
		idle = after.Idle - before.Idle
	}
	if idle >= total {
		return 0
	}
	return clamp(100*float64(total-idle)/float64(total), 0, 100)
}

// Memory is what /proc/meminfo says about memory and swap, in bytes.
type Memory struct {
	TotalBytes     int64
	AvailableBytes int64
	SwapTotalBytes int64
	SwapFreeBytes  int64
}

// UsedBytes is total minus available.
func (m Memory) UsedBytes() int64 { return clampInt(m.TotalBytes-m.AvailableBytes, 0, m.TotalBytes) }

// SwapUsedBytes is swap total minus swap free.
func (m Memory) SwapUsedBytes() int64 {
	return clampInt(m.SwapTotalBytes-m.SwapFreeBytes, 0, m.SwapTotalBytes)
}

// ParseMeminfo reads MemTotal, MemAvailable, SwapTotal and SwapFree from
// the content of /proc/meminfo. Without MemAvailable (kernels before 3.14)
// available is MemFree + Buffers + Cached.
func ParseMeminfo(b []byte) (Memory, error) {
	kb := map[string]int64{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || n < 0 || n > 1<<53 {
			continue
		}
		if len(f) > 1 && f[1] != "kB" {
			continue
		}
		kb[strings.TrimSpace(key)] = n
	}
	if err := sc.Err(); err != nil {
		return Memory{}, fmt.Errorf("sysinfo: /proc/meminfo: %w", err)
	}
	total, ok := kb["MemTotal"]
	if !ok || total <= 0 {
		return Memory{}, errors.New("sysinfo: /proc/meminfo: no MemTotal")
	}
	avail, ok := kb["MemAvailable"]
	if !ok {
		avail = kb["MemFree"] + kb["Buffers"] + kb["Cached"]
	}
	m := Memory{TotalBytes: total * 1024, AvailableBytes: avail * 1024,
		SwapTotalBytes: kb["SwapTotal"] * 1024, SwapFreeBytes: kb["SwapFree"] * 1024}
	m.AvailableBytes = clampInt(m.AvailableBytes, 0, m.TotalBytes)
	m.SwapFreeBytes = clampInt(m.SwapFreeBytes, 0, m.SwapTotalBytes)
	return m, nil
}

// Load is the load average over 1, 5 and 15 minutes.
type Load struct{ One, Five, Fifteen float64 }

// ParseLoadavg reads the content of /proc/loadavg.
func ParseLoadavg(b []byte) (Load, error) {
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return Load{}, errors.New("sysinfo: /proc/loadavg: short")
	}
	var out [3]float64
	for i := range out {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return Load{}, fmt.Errorf("sysinfo: /proc/loadavg: field %d", i+1)
		}
		out[i] = v
	}
	return Load{One: out[0], Five: out[1], Fifteen: out[2]}, nil
}

// CPUInfo is the processor model and the number of logical CPUs listed
// in /proc/cpuinfo.
type CPUInfo struct {
	// Model is "" when the file names none (common on ARM).
	Model string
	// Cores is the number of "processor" entries; 0 when none.
	Cores int
}

// ParseCPUInfo reads the content of /proc/cpuinfo: the first "model name"
// (x86), else "Model" or "Hardware" (ARM boards), and the processors.
func ParseCPUInfo(b []byte) CPUInfo {
	var out CPUInfo
	names := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		key, val, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch key {
		case "processor":
			out.Cores++
		case "model name", "Model", "Hardware":
			if _, seen := names[key]; !seen && val != "" {
				names[key] = val
			}
		}
	}
	for _, k := range []string{"model name", "Model", "Hardware"} {
		if v := names[k]; v != "" {
			out.Model = cleanText(strings.Join(strings.Fields(v), " "), 200)
			break
		}
	}
	return out
}

// ParseOSRelease returns PRETTY_NAME (else NAME) of an os-release file,
// unquoted as the shell would; "" when it has neither.
func ParseOSRelease(b []byte) string {
	vals := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vals[key] = unquoteShell(val)
	}
	for _, k := range []string{"PRETTY_NAME", "NAME"} {
		if v := cleanText(vals[k], 200); v != "" {
			return v
		}
	}
	return ""
}

// unquoteShell undoes the quoting os-release(5) allows: a value in double
// quotes (with backslash escapes of $ " \ and `) or in single quotes.
func unquoteShell(v string) string {
	switch {
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		inner := v[1 : len(v)-1]
		var sb strings.Builder
		for i := 0; i < len(inner); i++ {
			c := inner[i]
			if c == '\\' && i+1 < len(inner) && strings.IndexByte("$\"\\`", inner[i+1]) >= 0 {
				i++
				c = inner[i]
			}
			sb.WriteByte(c)
		}
		return sb.String()
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return v[1 : len(v)-1]
	}
	return v
}

// ParseStatmRSS returns the resident set size from the content of
// /proc/self/statm (in pages, the second field) and the page size.
func ParseStatmRSS(b []byte, pageSize int) (int64, error) {
	f := strings.Fields(string(b))
	if len(f) < 2 || pageSize <= 0 {
		return 0, errors.New("sysinfo: statm: short")
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil || pages < 0 || pages > (1<<62)/int64(pageSize) {
		return 0, errors.New("sysinfo: statm: bad resident field")
	}
	return pages * int64(pageSize), nil
}

// cleanText drops control and invalid characters and surrounding space,
// and keeps at most n runes.
func cleanText(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > n {
		s = strings.TrimSpace(string([]rune(s)[:n]))
	}
	return s
}

func clamp(v, lo, hi float64) float64 { return max(lo, min(hi, v)) }

func clampInt(v, lo, hi int64) int64 { return max(lo, min(hi, v)) }
