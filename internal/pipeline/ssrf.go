package pipeline

import (
	"net/http"
	"time"

	"github.com/bullship-industries/bullship/internal/outbound"
)

const outboundTimeout = 30 * time.Second

// newOutboundClient is the client for the http and metric_gate blocks.
func newOutboundClient() *http.Client {
	return outbound.Client(outboundTimeout)
}
