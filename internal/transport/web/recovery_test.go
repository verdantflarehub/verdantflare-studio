package web

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

type recoveryLogs struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (logs *recoveryLogs) Write(raw []byte) (int, error) {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	return logs.buffer.Write(raw)
}
func (logs *recoveryLogs) String() string {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	return logs.buffer.String()
}
func (logs *recoveryLogs) Reset() {
	logs.mu.Lock()
	defer logs.mu.Unlock()
	logs.buffer.Reset()
}

func recoveryLogFixture(t *testing.T) *recoveryLogs {
	t.Helper()
	logs := &recoveryLogs{}
	oldWriter, oldErrorWriter, oldLogger := gin.DefaultWriter, gin.DefaultErrorWriter, slog.Default()
	oldLogWriter, oldFlags, oldPrefix := log.Writer(), log.Flags(), log.Prefix()
	gin.DefaultWriter, gin.DefaultErrorWriter = logs, logs
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() {
		gin.DefaultWriter, gin.DefaultErrorWriter = oldWriter, oldErrorWriter
		slog.SetDefault(oldLogger)
		log.SetOutput(oldLogWriter)
		log.SetFlags(oldFlags)
		log.SetPrefix(oldPrefix)
	})
	return logs
}

func recoveryRequest() *http.Request {
	r := httptest.NewRequest("POST", "https://studio.example.invalid/fixture-failure?state=CANARY_QUERY", strings.NewReader("CANARY_BODY"))
	r.Header.Set("Authorization", "Bearer CANARY_BEARER")
	r.Header.Set("Cookie", "vf_session=CANARY_COOKIE")
	r.Header.Set("X-CSRF-Token", "CANARY_CSRF")
	r.Header.Set("Referer", "https://studio.example.invalid/?state=CANARY_REFERER")
	return r
}

func TestProductionRecoveryDoesNotLogSensitiveRequest(t *testing.T) {
	logs := recoveryLogFixture(t)
	router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
	router.POST("/fixture-failure", func(c *gin.Context) { panic("CANARY_PANIC") })
	logs.Reset()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, recoveryRequest())
	if w.Code != 500 || w.Body.Len() != 0 {
		t.Fatal("panic did not return an empty server failure")
	}
	if strings.Contains(logs.String(), "CANARY_") || strings.Contains(logs.String(), "/fixture-failure") || strings.Contains(logs.String(), "recovery_test.go") {
		t.Fatal("production recovery disclosed request, panic or stack data")
	}
}

func TestProductionRecoveryDiscardsUncommittedResponse(t *testing.T) {
	recoveryLogFixture(t)
	router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
	router.POST("/fixture-failure", func(c *gin.Context) {
		c.Header("Set-Cookie", "vf_session=CANARY_RESPONSE_COOKIE")
		c.Header("Location", "https://studio.example.invalid/?code=CANARY_RESPONSE_CODE")
		c.Header("X-Internal-Debug", "CANARY_RESPONSE_HEADER")
		c.Writer.Header()["sEt-CoOkIe"] = []string{"CANARY_NONCANONICAL_HEADER"}
		c.Status(302)
		panic("CANARY_PANIC")
	})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, recoveryRequest())
	if w.Code != 500 || w.Body.Len() != 0 || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" || w.Header().Get("X-Internal-Debug") != "" {
		t.Fatal("uncommitted response escaped panic recovery")
	}
	for _, values := range w.Header() {
		if strings.Contains(strings.Join(values, " "), "CANARY_") {
			t.Fatal("noncanonical header escaped panic recovery")
		}
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("server failure lacks fixed response boundaries")
	}
}

type recoveryPanicValue struct{ formatted *bool }

func (v recoveryPanicValue) String() string {
	*v.formatted = true
	return "CANARY_FORMATTED_PANIC"
}

func TestProductionRecoveryNeverFormatsPanic(t *testing.T) {
	logs := recoveryLogFixture(t)
	formatted := false
	router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
	router.POST("/fixture-failure", func(c *gin.Context) { panic(recoveryPanicValue{&formatted}) })
	logs.Reset()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, recoveryRequest())
	if formatted || w.Code != 500 || !strings.Contains(logs.String(), `"operation":"http_recovery"`) || strings.Contains(logs.String(), "CANARY_") {
		t.Fatal("panic value formatted or fixed failure event missing")
	}
}

func TestProductionRecoveryPreservesStreamingAbort(t *testing.T) {
	for _, mode := range []string{"sentinel", "committed", "flushed"} {
		t.Run(mode, func(t *testing.T) {
			logs := recoveryLogFixture(t)
			router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
			router.POST("/fixture-failure", func(c *gin.Context) {
				if mode == "sentinel" {
					panic(http.ErrAbortHandler)
				}
				c.Writer.WriteHeaderNow()
				if mode == "flushed" {
					c.Writer.Write([]byte("partial-body"))
					c.Writer.Flush()
				}
				panic([]string{"CANARY_UNCOMPARABLE_PANIC"})
			})
			logs.Reset()
			w := httptest.NewRecorder()
			var value any
			func() {
				defer func() { value = recover() }()
				router.ServeHTTP(w, recoveryRequest())
			}()
			if value != http.ErrAbortHandler || strings.Contains(logs.String(), "CANARY_") || w.Code != 200 {
				t.Fatal("stream abort was swallowed, changed or logged unsafely")
			}
			if mode == "sentinel" && logs.String() != "" {
				t.Fatal("expected transport abort logged as an application failure")
			}
			if mode == "flushed" && w.Body.String() != "partial-body" {
				t.Fatal("error bytes appended to partial media")
			}
		})
	}
}

func TestProductionRecoveryPreservesNormalResponse(t *testing.T) {
	logs := recoveryLogFixture(t)
	router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
	router.POST("/fixture-failure", func(c *gin.Context) {
		c.Header("X-Fixture", "retained")
		c.String(201, "ordinary response")
	})
	logs.Reset()
	w := httptest.NewRecorder()
	router.ServeHTTP(w, recoveryRequest())
	if w.Code != 201 || w.Body.String() != "ordinary response" || w.Header().Get("X-Fixture") != "retained" || logs.String() != "" {
		t.Fatal("normal response changed or request data logged")
	}
}

func TestHTTPErrorLogConsumesOnlyFixedEvents(t *testing.T) {
	logs := recoveryLogFixture(t)
	logger := NewHTTPErrorLog()
	raw := []byte("CANARY_QUERY CANARY_COOKIE CANARY_PANIC stack/file.go")
	if n, err := logger.Writer().Write(raw); n != len(raw) || err != nil {
		t.Fatal("server error sink did not consume original bytes")
	}
	logger.Print("CANARY_FORMATTED_SERVER_ERROR")
	if strings.Contains(logs.String(), "CANARY_") || strings.Contains(logs.String(), "stack/file.go") || strings.Count(logs.String(), `"operation":"http_transport"`) != 2 {
		t.Fatal("HTTP error sink disclosed raw bytes or lost fixed events")
	}
}

// These two tests open real HTTP listeners and run only in the isolated dev
// container. A recorder cannot prove that a truncated response fails to read.
func TestProductionHTTPRecoveryTruncationFailsRead(t *testing.T) {
	logs := recoveryLogFixture(t)
	router, _ := NewServer(nil, "https://studio.example.invalid", fstest.MapFS{})
	router.POST("/fixture-failure", func(c *gin.Context) {
		c.Writer.Write([]byte("partial-body"))
		c.Writer.Flush()
		panic("CANARY_NETWORK_PANIC")
	})
	logs.Reset()
	server := httptest.NewUnstartedServer(router)
	server.Config.ErrorLog = NewHTTPErrorLog()
	server.Start()
	defer server.Close()
	r := recoveryRequest()
	r.URL.Scheme = "http"
	r.URL.Host = strings.TrimPrefix(server.URL, "http://")
	r.RequestURI = ""
	response, err := server.Client().Do(r)
	if err != nil {
		t.Fatal("fixture stream did not start")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if response.StatusCode != 200 || string(raw) != "partial-body" || err == nil {
		t.Fatal("truncated body presented as complete success")
	}
	server.Close()
	if strings.Contains(logs.String(), "CANARY_") || !strings.Contains(logs.String(), `"operation":"http_recovery"`) || strings.Contains(logs.String(), `"operation":"http_transport"`) {
		t.Fatal("stream failure disclosed raw data or sentinel reached error log")
	}
}

func TestProductionHTTPErrorLogRedactsOuterPanic(t *testing.T) {
	logs := recoveryLogFixture(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("CANARY_OUTER_PANIC") }))
	server.Config.ErrorLog = NewHTTPErrorLog()
	server.Start()
	defer server.Close()
	r := recoveryRequest()
	r.URL.Scheme = "http"
	r.URL.Host = strings.TrimPrefix(server.URL, "http://")
	r.RequestURI = ""
	if response, err := server.Client().Do(r); err == nil {
		response.Body.Close()
		t.Fatal("outer panic returned a complete response")
	}
	server.Close()
	if strings.Contains(logs.String(), "CANARY_") || strings.Contains(logs.String(), "recovery_test.go") || !strings.Contains(logs.String(), `"operation":"http_transport"`) {
		t.Fatal("actual net/http panic leaked data or bypassed fixed error sink")
	}
}
