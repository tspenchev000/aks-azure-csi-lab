package main

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
)

// maxDelay stays well below the server's write timeout of 10 seconds.
const maxDelay = 5 * time.Second

// parseDelay reads a range such as "1ms-1000ms".
func parseDelay(s string) (lowest, highest time.Duration, err error) {
	from, to, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("%q is not a range such as 1ms-1000ms", s)
	}
	if lowest, err = time.ParseDuration(from); err != nil {
		return 0, 0, err
	}
	if highest, err = time.ParseDuration(to); err != nil {
		return 0, 0, err
	}
	if lowest < 0 || highest < lowest || highest > maxDelay {
		return 0, 0, fmt.Errorf("%q must go from low to high, up to %s", s, maxDelay)
	}
	return lowest, highest, nil
}

// delayRequests makes every page wait for a random time, to have something to
// see in the metrics and traces. The probes and the style sheet don't wait.
// The request is passed on unchanged, because metrics.measure reads its route.
func delayRequests(next http.Handler, lowest, highest time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/livez" || r.URL.Path == "/readyz" || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		// A span of its own shows in a trace how much of the time was made up.
		_, span := otel.Tracer("goapp").Start(r.Context(), "random delay")
		timer := time.NewTimer(lowest + rand.N(highest-lowest+1))
		defer timer.Stop()
		select {
		case <-timer.C:
			span.End()
		case <-r.Context().Done(): // the visitor is gone
			span.End()
			return
		}
		next.ServeHTTP(w, r)
	})
}
