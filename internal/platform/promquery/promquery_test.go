package promquery

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newClient(t *testing.T, base string, o Options) *Client {
	t.Helper()
	o.BaseURL = base
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestNewRejectsBadURLs(t *testing.T) {
	for _, u := range []string{"", "prometheus:9090", "ftp://p:9090", "http://", "http://u:p@p:9090", "http://p:9090/?x=1",
		"http://p:9090/#f", "/api"} {
		if _, err := New(Options{BaseURL: u}); err == nil {
			t.Errorf("%q accepted", u)
		}
	}
	for _, u := range []string{"http://prometheus:9090", "http://prometheus:9090/", "https://m.example.com/prom/"} {
		if _, err := New(Options{BaseURL: u}); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
}

func TestQueryRequestAndVector(t *testing.T) {
	var got atomic.Value
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Method + " " + r.URL.Path + "?" + r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
			{"metric":{"queue":"default"},"value":[1766138400.5,"12.5"]},
			{"metric":{"queue":"mail"},"value":[1766138400.5,"NaN"]},
			{"metric":{},"value":[1766138400.5,"+Inf"]}]}}`))
	})
	c := newClient(t, srv.URL+"/prom/", Options{})
	at := time.Date(2025, 12, 19, 10, 0, 0, 500e6, time.UTC)
	res, err := c.Query(context.Background(), `sum(x{a="b"})`, at)
	if err != nil {
		t.Fatal(err)
	}
	if want := "GET /prom/api/v1/query?query=sum%28x%7Ba%3D%22b%22%7D%29&time=1766138400.500"; got.Load() != want {
		t.Fatalf("request %q, want %q", got.Load(), want)
	}
	if res.Type != "vector" || len(res.Series) != 3 {
		t.Fatalf("result: %+v", res)
	}
	if s := res.Series[0]; s.Metric["queue"] != "default" || len(s.Points) != 1 || s.Points[0].Value != 12.5 || !s.Points[0].At.Equal(at) {
		t.Fatalf("first: %+v", s)
	}
	// NaN and +Inf are no value.
	if len(res.Series[1].Points) != 0 || len(res.Series[2].Points) != 0 {
		t.Fatalf("non-finite values kept: %+v", res.Series[1:])
	}
}

func TestQueryRangeMatrixAndScalar(t *testing.T) {
	var got atomic.Value
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.URL.Path + "?" + r.URL.RawQuery)
		if r.URL.Path == "/api/v1/query" {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1766138400,"3"]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{},"values":[[1766138400,"1"],[1766138460,"NaN"],[1766138580,"-Inf"],[1766138640,"4e3"]]}]}}`))
	})
	c := newClient(t, srv.URL, Options{})
	start := time.Unix(1766138400, 0)
	res, err := c.QueryRange(context.Background(), "up", start, start.Add(5*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/api/v1/query_range?end=1766138700.000&query=up&start=1766138400.000&step=60"; got.Load() != want {
		t.Fatalf("request %q, want %q", got.Load(), want)
	}
	if res.Type != "matrix" || len(res.Series) != 1 {
		t.Fatalf("result: %+v", res)
	}
	pts := res.Series[0].Points
	if len(pts) != 2 || pts[0].Value != 1 || pts[1].Value != 4000 || pts[1].At.Unix() != 1766138640 {
		t.Fatalf("points: %+v", pts)
	}

	res, err = c.Query(context.Background(), "scalar(up)", start)
	if err != nil {
		t.Fatal(err)
	}
	if res.Type != "scalar" || len(res.Series) != 1 || len(res.Series[0].Points) != 1 || res.Series[0].Points[0].Value != 3 {
		t.Fatalf("scalar: %+v", res)
	}

	if _, err := c.QueryRange(context.Background(), "up", start, start.Add(-time.Second), time.Minute); err == nil {
		t.Fatal("end before start accepted")
	}
	if _, err := c.QueryRange(context.Background(), "up", start, start, 0); err == nil {
		t.Fatal("zero step accepted")
	}
}

func TestQueryErrors(t *testing.T) {
	const secret = "BODY-MUST-NOT-LEAK"
	cases := map[string]struct {
		status      int
		body        string
		unreachable bool
		errType     string
	}{
		"bad_data 400":        {400, `{"status":"error","errorType":"bad_data","error":"parse error at char 5"}`, false, "bad_data"},
		"execution 422":       {422, `{"status":"error","errorType":"execution","error":"many-to-many matching"}`, false, "execution"},
		"error in 200":        {200, `{"status":"error","errorType":"internal","error":"x"}`, false, "internal"},
		"200 not JSON":        {200, `<html>` + secret + `</html>`, false, "invalid_response"},
		"200 bad data":        {200, `{"status":"success","data":{"resultType":"matrix","result":{"a":1}}}`, false, "invalid_response"},
		"200 bad value":       {200, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"x"]}]}}`, false, "invalid_response"},
		"200 unknown type":    {200, `{"status":"success","data":{"resultType":"string","result":[1,"x"]}}`, false, "invalid_response"},
		"400 not Prometheus":  {400, `bad request ` + secret, true, ""},
		"503 timeout":         {503, `{"status":"error","errorType":"timeout","error":"query timed out"}`, true, ""},
		"500 with body":       {500, secret, true, ""},
		"404 wrong base path": {404, `404 page not found ` + secret, true, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := newClient(t, srv.URL, Options{}).Query(context.Background(), "up", time.Now())
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error carries the body: %v", err)
			}
			if got := errors.Is(err, ErrUnreachable); got != tc.unreachable {
				t.Fatalf("unreachable = %v: %v", got, err)
			}
			if !tc.unreachable {
				var qe *QueryError
				if !errors.As(err, &qe) || qe.Type != tc.errType {
					t.Fatalf("want QueryError %s, got %v", tc.errType, err)
				}
			}
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var followed atomic.Int32
	target := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		followed.Add(1)
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	})
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	})
	_, err := newClient(t, srv.URL, Options{}).Query(context.Background(), "up", time.Now())
	if !errors.Is(err, ErrUnreachable) || followed.Load() != 0 {
		t.Fatalf("err %v, followed %d", err, followed.Load())
	}
}

func TestBodyLimit(t *testing.T) {
	big := `{"status":"success","data":{"resultType":"vector","result":[` + strings.Repeat(`{"metric":{},"value":[1,"1"]},`, 100) +
		`{"metric":{},"value":[1,"1"]}]}}`
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(big)) })
	_, err := newClient(t, srv.URL, Options{MaxBodyBytes: 512}).Query(context.Background(), "up", time.Now())
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Type != "invalid_response" {
		t.Fatalf("over the limit: %v", err)
	}
	res, err := newClient(t, srv.URL, Options{}).Query(context.Background(), "up", time.Now())
	if err != nil || len(res.Series) != 101 {
		t.Fatalf("under the default limit: %v (%d)", err, len(res.Series))
	}
}

func TestUnreachable(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if _, err := newClient(t, closed.URL, Options{}).Query(context.Background(), "up", time.Now()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("closed server: %v", err)
	}

	release := make(chan struct{})
	slow := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	defer close(release)
	start := time.Now()
	_, err := newClient(t, slow.URL, Options{Timeout: 100 * time.Millisecond}).Query(context.Background(), "up", time.Now())
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("slow server: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("timeout not applied: %v", d)
	}

	// The caller's context bounds it too.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := newClient(t, slow.URL, Options{}).Query(ctx, "up", time.Now()); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("cancelled: %v", err)
	}
}
