package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"ackfork/api"
	"ackfork/history"
	"ackfork/lab"
	"ackfork/review"
)

func start(t *testing.T) *httptest.Server {
	site := fstest.MapFS{"index.html": {Data: []byte(`<meta name="ackfork-engine" content="browser">`)}}
	s := httptest.NewServer(New(&api.Engine{Registry: &review.Registry{}}, site))
	t.Cleanup(s.Close)
	return s
}

func send(t *testing.T, s *httptest.Server, path, body string, edit func(*http.Request)) (int, string) {
	t.Helper()
	r, _ := http.NewRequest("POST", s.URL+"/api/"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if edit != nil {
		edit(r)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func request(extra string) string {
	r, _ := lab.Scenario("last-seat")
	b, _ := json.Marshal(r)
	return `{"recipe":` + string(b) + extra + `}`
}

func TestOnlyLocalPagesMayCall(t *testing.T) {
	s := start(t)
	for name, c := range map[string]struct {
		want int
		edit func(*http.Request)
	}{
		"same origin":    {200, func(r *http.Request) { r.Header.Set("Origin", s.URL) }},
		"no origin":      {200, nil},
		"other site":     {403, func(r *http.Request) { r.Header.Set("Origin", "https://example.com") }},
		"other port":     {403, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") }},
		"null origin":    {403, func(r *http.Request) { r.Header.Set("Origin", "null") }},
		"rebound host":   {403, func(r *http.Request) { r.Host = "evil.example" }},
		"simple form":    {415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		"lookalike host": {403, func(r *http.Request) { r.Host = "localhost.evil.example" }},
	} {
		if got, body := send(t, s, "info", "{}", c.edit); got != c.want {
			t.Errorf("%s: %d %s", name, got, body)
		}
	}
	if err := Serve("0.0.0.0:0", nil, nil); err == nil {
		t.Error("bound a public address")
	}
}

func TestPageLearnsItIsLocal(t *testing.T) {
	res, err := http.Get(start(t).URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(b), `content="local"`) || !strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("%s %v", b, res.Header)
	}
}

func TestSafeIsTheDefaultAndFaultsAreNamed(t *testing.T) {
	s := start(t)
	var run api.Run
	_, body := send(t, s, "run", request(""), nil)
	if err := json.Unmarshal([]byte(body), &run); err != nil || run.Trace.Policy != "safe" || run.Side.Contract.Contract != history.Legal {
		t.Fatalf("%s %v", body[:min(200, len(body))], err)
	}
	_, body = send(t, s, "run", request(`,"policy":"early"`), nil)
	if err := json.Unmarshal([]byte(body), &run); err != nil || run.Side.Contract.Contract != history.Violated || !run.Side.Build.Teaching {
		t.Fatalf("early: %v", err)
	}
}

func TestBadRequestsAreRefused(t *testing.T) {
	s := start(t)
	for name, c := range map[string]struct{ path, body, says string }{
		"unknown policy":     {"run", request(`,"policy":"evil"`), "unknown policy"},
		"unknown field":      {"run", request(`,"command":"rm"`), "unknown field"},
		"path as build":      {"review", request(`,"baseline":"../../bin/sh","candidate":"safe","separate":true`), "no registered build"},
		"path as policy":     {"review", request(`,"baseline":"/bin/sh","candidate":"safe"`), "unknown policy"},
		"huge budget":        {"review", request(`,"baseline":"early","candidate":"safe","reduce":true,"budget":999999`), "budget"},
		"path as test name":  {"export", request(`,"baseline":"early","candidate":"safe","name":"../x"`), "lowercase"},
		"export without fix": {"export", request(`,"baseline":"safe","candidate":"safe","name":"x"`), "only a verified fix"},
		"no toolchain":       {"export/verify", request(`,"baseline":"early","candidate":"safe","name":"x"`), "local server"},
		"unknown route":      {"shell", request(""), "unknown request"},
		"not json":           {"run", "{", "request"},
		"unknown profile":    {"generate", `{"profile":"x","seed":1}`, "unknown profile"},
		"fork into the past": {"fork", request(`,"policy":"safe","at":300,"actions":[{"id":"h","at":10,"kind":"heal"}]`), "not after the fork"},
		"altered trace":      {"trace", `{"schema":"ackfork.trace/v1"}`, "recipe schema"},
	} {
		if code, body := send(t, s, c.path, c.body, nil); code != 400 || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _ := send(t, s, "run", strings.Repeat("x", 2<<20), nil); code != 413 {
		t.Errorf("oversize body: %d", code)
	}
}
