// Package promquery is a small read-only client of the Prometheus HTTP API
// (instant and range queries, https://prometheus.io/docs/prometheus/latest/querying/api/).
// The API uses it to show the application's own metrics on the System page
// (GET /api/v1/admin/system/app-metrics).
//
// It is bounded: every request has a timeout, the response body is read up
// to a limit, redirects are not followed and no proxy is used. It never
// logs, and errors never carry the response body.
package promquery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTimeout bounds one request.
	DefaultTimeout = 5 * time.Second
	// DefaultMaxBodyBytes bounds one response body.
	DefaultMaxBodyBytes = 8 << 20
)

// ErrUnreachable: Prometheus did not answer usefully (connection refused,
// timeout, redirect or another status than 2xx, 400 and 422).
var ErrUnreachable = errors.New("promquery: prometheus unreachable")

// QueryError is Prometheus refusing or failing one query (HTTP 400 or 422,
// or a 2xx answer with status "error"), or an answer that cannot be read.
// Prometheus itself is reachable.
type QueryError struct {
	// Type is Prometheus's errorType (bad_data, execution, ...), or
	// "invalid_response" for an answer that cannot be read.
	Type string
	// Message is Prometheus's error text (it never holds the response body
	// otherwise).
	Message string
}

func (e *QueryError) Error() string {
	return fmt.Sprintf("promquery: query failed (%s): %s", e.Type, e.Message)
}

// Point is one value of a series. Values that are not finite (NaN, ±Inf)
// are left out.
type Point struct {
	At    time.Time
	Value float64
}

// Series is one labelled series of a result.
type Series struct {
	Metric map[string]string
	// Points is oldest first; a vector or scalar has at most one.
	Points []Point
}

// Result is the answer to a query: for "vector" one Series per element,
// for "matrix" one per series, for "scalar" a single Series without
// labels.
type Result struct {
	Type   string
	Series []Series
}

// Options configure a Client.
type Options struct {
	// BaseURL is Prometheus's base URL, e.g. http://prometheus:9090.
	BaseURL string
	// Timeout bounds one request (default DefaultTimeout).
	Timeout time.Duration
	// MaxBodyBytes bounds one response body (default DefaultMaxBodyBytes).
	MaxBodyBytes int64
	// Transport defaults to a dedicated transport without proxy.
	Transport http.RoundTripper
}

// Client queries one Prometheus server. It is safe for concurrent use.
type Client struct {
	base    *url.URL
	http    *http.Client
	timeout time.Duration
	maxBody int64
}

// New returns a client of the Prometheus at o.BaseURL.
func New(o Options) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(o.BaseURL), "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("promquery: base URL must be an http or https URL without credentials, query or fragment")
	}
	c := &Client{base: u, timeout: o.Timeout, maxBody: o.MaxBodyBytes}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	if c.maxBody <= 0 {
		c.maxBody = DefaultMaxBodyBytes
	}
	tr := o.Transport
	if tr == nil {
		// Prometheus is an internal service: no proxy from the
		// environment, a few idle connections for the concurrent queries.
		tr = &http.Transport{
			Proxy:                 nil,
			MaxIdleConnsPerHost:   8,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   c.timeout,
			ResponseHeaderTimeout: c.timeout,
		}
	}
	c.http = &http.Client{Transport: tr, Timeout: c.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return c, nil
}

// Query evaluates an instant query at t (GET /api/v1/query).
func (c *Client) Query(ctx context.Context, query string, t time.Time) (Result, error) {
	q := url.Values{"query": {query}, "time": {formatTime(t)}}
	return c.get(ctx, "/api/v1/query", q)
}

// QueryRange evaluates a range query from start to end every step
// (GET /api/v1/query_range).
func (c *Client) QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) (Result, error) {
	if step <= 0 || end.Before(start) {
		return Result{}, errors.New("promquery: invalid range")
	}
	q := url.Values{"query": {query}, "start": {formatTime(start)}, "end": {formatTime(end)},
		"step": {strconv.FormatFloat(step.Seconds(), 'f', -1, 64)}}
	return c.get(ctx, "/api/v1/query_range", q)
}

// formatTime is Unix seconds with millisecond precision.
func formatTime(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', 3, 64)
}

// apiResponse is Prometheus's envelope.
type apiResponse struct {
	Status    string          `json:"status"`
	Data      json.RawMessage `json:"data"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
}

type apiData struct {
	ResultType string          `json:"resultType"`
	Result     json.RawMessage `json:"result"`
}

type apiSample struct {
	Metric map[string]string `json:"metric"`
	Value  json.RawMessage   `json:"value"`
	Values []json.RawMessage `json:"values"`
}

func (c *Client) get(ctx context.Context, path string, q url.Values) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	u := *c.base
	u.Path = c.base.Path + path
	u.RawPath = ""
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, fmt.Errorf("promquery: request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// The URL of a url.Error holds the query, not a secret; still,
		// keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return Result{}, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }() // read-only; a close error changes nothing
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return Result{}, fmt.Errorf("%w: reading the answer: %w", ErrUnreachable, err)
	}
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	if !ok && resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusUnprocessableEntity {
		return Result{}, fmt.Errorf("%w: HTTP status %d", ErrUnreachable, resp.StatusCode)
	}
	if int64(len(body)) > c.maxBody {
		return Result{}, &QueryError{Type: "invalid_response", Message: fmt.Sprintf("answer larger than %d bytes", c.maxBody)}
	}
	var env apiResponse
	if err := json.Unmarshal(body, &env); err != nil {
		if !ok {
			// 400/422 without Prometheus's envelope: not Prometheus.
			return Result{}, fmt.Errorf("%w: HTTP status %d", ErrUnreachable, resp.StatusCode)
		}
		return Result{}, &QueryError{Type: "invalid_response", Message: "answer is not JSON"}
	}
	if env.Status != "success" {
		if env.Status != "error" && !ok {
			return Result{}, fmt.Errorf("%w: HTTP status %d", ErrUnreachable, resp.StatusCode)
		}
		return Result{}, &QueryError{Type: orDefault(env.ErrorType, "unknown"), Message: truncate(env.Error, 300)}
	}
	if !ok {
		return Result{}, fmt.Errorf("%w: HTTP status %d", ErrUnreachable, resp.StatusCode)
	}
	return parseData(env.Data)
}

func parseData(raw json.RawMessage) (Result, error) {
	var d apiData
	if err := json.Unmarshal(raw, &d); err != nil {
		return Result{}, &QueryError{Type: "invalid_response", Message: "data is not an object"}
	}
	out := Result{Type: d.ResultType, Series: []Series{}}
	bad := func(what string) (Result, error) {
		return Result{}, &QueryError{Type: "invalid_response", Message: what}
	}
	switch d.ResultType {
	case "scalar":
		p, ok, err := parsePoint(d.Result)
		if err != nil {
			return bad("scalar: " + err.Error())
		}
		s := Series{Metric: map[string]string{}, Points: []Point{}}
		if ok {
			s.Points = append(s.Points, p)
		}
		out.Series = append(out.Series, s)
	case "vector", "matrix":
		var samples []apiSample
		if err := json.Unmarshal(d.Result, &samples); err != nil {
			return bad(d.ResultType + ": result is not a list")
		}
		for _, smp := range samples {
			s := Series{Metric: smp.Metric, Points: []Point{}}
			if s.Metric == nil {
				s.Metric = map[string]string{}
			}
			values := smp.Values
			if d.ResultType == "vector" {
				values = []json.RawMessage{smp.Value}
			}
			for _, v := range values {
				p, ok, err := parsePoint(v)
				if err != nil {
					return bad(d.ResultType + ": " + err.Error())
				}
				if ok {
					s.Points = append(s.Points, p)
				}
			}
			out.Series = append(out.Series, s)
		}
	default:
		return bad("unsupported result type " + strconv.Quote(truncate(d.ResultType, 20)))
	}
	return out, nil
}

// parsePoint reads [unixSeconds, "value"]; ok is false for a value that is
// not finite.
func parsePoint(raw json.RawMessage) (Point, bool, error) {
	var pair []json.RawMessage
	if err := json.Unmarshal(raw, &pair); err != nil || len(pair) != 2 {
		return Point{}, false, errors.New("value is not a [time, value] pair")
	}
	var ts float64
	if err := json.Unmarshal(pair[0], &ts); err != nil || math.IsNaN(ts) || math.IsInf(ts, 0) {
		return Point{}, false, errors.New("time is not a number")
	}
	var s string
	if err := json.Unmarshal(pair[1], &s); err != nil {
		return Point{}, false, errors.New("value is not a string")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		// ParseFloat accepts NaN and ±Inf; anything else is not a number.
		return Point{}, false, errors.New("value is not a number")
	}
	at := time.UnixMilli(int64(math.Round(ts * 1000))).UTC()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return Point{At: at}, false, nil
	}
	return Point{At: at, Value: v}, true, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
