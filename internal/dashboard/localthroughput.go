// The Local throughput panel (card lw-5): what the local lane actually got
// done in the last 24 hours, and the 1-worker vs 2-worker comparison the
// owner needs before raising the worker count.
//
// The numbers come from internal/throughput, which reads the job store and
// one scrape of the brain's /metrics; the panel is read-only. The worker
// count itself lives on the queue page's Local workers switch, which talks
// to /api/local-workers (card lw-4).
package dashboard

import (
	"fmt"
	"net/http"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/throughput"
)

// handleLocalThroughput serves GET /api/local-throughput: the report as
// JSON.
func (s *Server) handleLocalThroughput(w http.ResponseWriter, r *http.Request) {
	rep, err := s.localThroughput()
	if err != nil {
		http.Error(w, "local throughput: "+err.Error(), http.StatusInternalServerError)
		return
	}
	respondJSON(w, rep)
}

// handleLocalThroughputHTML renders the panel as an HTML fragment for the
// page's periodic refresh.
func (s *Server) handleLocalThroughputHTML(w http.ResponseWriter, r *http.Request) {
	rep, err := s.localThroughput()
	if err != nil {
		http.Error(w, "local throughput: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.renderPage(w, "local-throughput-section", rep)
}

func (s *Server) localThroughput() (throughput.Report, error) {
	st, err := s.openAgentJobStore()
	if err != nil {
		return throughput.Report{}, err
	}
	return throughput.Build(st, &throughput.Engine{}, time.Now().UTC(), throughput.DefaultWindow)
}

// wallText renders a wall time for the throughput panel ("1 h 04 m",
// "12 m 30 s"): the panel compares rounds, so minutes matter more than
// seconds.
func wallText(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	m := int(d / time.Minute)
	if m == 0 {
		return fmt.Sprintf("%d s", int(d/time.Second))
	}
	if m < 60 {
		return fmt.Sprintf("%d m", m)
	}
	return fmt.Sprintf("%d h %02d m", m/60, m%60)
}
