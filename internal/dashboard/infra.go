// Infra endpoints on the dashboard (pgq-3): the settings page gains an
// "Infrastructure" section that edits the shared postgres and rabbitmq
// endpoints, and GET /api/infra serves the block to nodes that do not
// hold the settings file (internal/infra resolution step 3).
//
// The endpoint is public on the LAN like /healthz. That is safe because
// the block carries secret NAMES, never values — settings.Endpoint has
// no field a password can land in, and the values live in the secrets
// store, which nothing here reads.
//
// The answer also carries the endpoint remote clients are told to use
// (settings.AdvertisedRabbitMQ, JDB t10) — the box's LAN address on the
// AMQPS listener — next to, and clearly separate from, the endpoints this
// box itself dials.
package dashboard

import (
	"net/http"
	"sort"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/specs"
)

// handleInfra serves GET /api/infra: the Infra block from the settings
// document. A settings file that cannot be read answers with the package
// defaults rather than an error — a node asking where postgres lives
// still deserves an answer.
func (s *Server) handleInfra(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, infraResponse{Infra: s.infraBlock(), AdvertisedRabbit: settings.AdvertisedRabbitMQ()})
}

// infraResponse is what GET /api/infra answers: the Infra block itself
// (the keys internal/infra's fetch decodes, unchanged) plus the endpoint
// REMOTE clients are told to use. The advertised line is a fact about this
// box's listener, not a stored setting — it never comes from the settings
// document and never changes what a box-local service dials (JDB t10).
type infraResponse struct {
	settings.Infra
	AdvertisedRabbit string `json:"advertised_rabbitmq"`
}

// infraBlock is the Infra block the page and the API both serve: the
// saved document's, or the defaults when the file is missing or broken.
func (s *Server) infraBlock() settings.Infra {
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		return settings.Default().Infra
	}
	return st.Infra
}

// restartRow is one line of "takes effect after a restart of": a service
// that depends on an endpoint, with what has to be restarted for it.
type restartRow struct {
	Spec    string   `json:"spec"`
	Name    string   `json:"name"`
	Compose []string `json:"compose"`
	Units   []string `json:"units"`
	Why     string   `json:"why"`
}

// restartList returns the services that depend on endpoint ("postgres" or
// "rabbitmq"), in spec order. It reads the embedded specs — the same
// source the System map is drawn from — so the list on the page and the
// list scripts/jarvis-infra-restart prints cannot drift apart in intent.
func restartList(endpoint string) ([]restartRow, error) {
	all, err := specs.All()
	if err != nil {
		return nil, err
	}
	var rows []restartRow
	for _, sp := range all {
		for _, e := range sp.DependsOn {
			if e.To != endpoint {
				continue
			}
			rows = append(rows, restartRow{
				Spec:    sp.ID,
				Name:    sp.Name,
				Compose: sp.Compose,
				Units:   sp.Units,
				Why:     e.Why,
			})
			break // one row per spec, however many edges name it
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Spec < rows[j].Spec })
	return rows, nil
}
