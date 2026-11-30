package web

import (
	"log"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// requestRecovery never formats the recovered value or serializes a request.
// Gin's normal writer is preserved, including flush/hijack and streaming aborts.
func requestRecovery(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			value := recover()
			if value == nil {
				return
			}
			if value == http.ErrAbortHandler {
				panic(http.ErrAbortHandler)
			}
			logger.Error("Studio request failed", "operation", "http_recovery", "outcome", "failed")
			c.Abort()
			if c.Writer.Written() {
				// A committed body cannot be replaced or declared successful.
				// net/http closes the connection/stream without logging this sentinel.
				panic(http.ErrAbortHandler)
			}
			clear(c.Writer.Header())
			c.Header("Cache-Control", "no-store")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Referrer-Policy", "no-referrer")
			c.AbortWithStatus(http.StatusInternalServerError)
		}()
		c.Next()
	}
}

type httpErrorSink struct{ logger *slog.Logger }

func (sink httpErrorSink) Write(raw []byte) (int, error) {
	if len(raw) != 0 {
		// net/http may send a panic value, URL, peer or TLS error here. None of
		// these bytes are forwarded, parsed or incorporated into the log event.
		sink.logger.Error("Studio transport failed", "operation", "http_transport", "outcome", "failed")
	}
	return len(raw), nil
}

// NewHTTPErrorLog is the production HTTP server error sink. It records a fixed
// event without the request-derived error or stack supplied by net/http.
func NewHTTPErrorLog() *log.Logger {
	return log.New(httpErrorSink{slog.Default()}, "", 0)
}
