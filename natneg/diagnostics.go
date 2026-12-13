// SPDX-License-Identifier: AGPL-3.0-only
package natneg

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
)

var successes, failures, invalidReports atomic.Uint64

// Network reports NATNEG client verdicts across games. It never includes a
// cookie or user endpoint and never infers gameplay from an acknowledgement.
func Network(w http.ResponseWriter, r *http.Request) {
	key := os.Getenv("WFC_DIAGNOSTICS_KEY")
	if len(key) < 32 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{"title": "wfc-natneg", "transport": "natneg", "counters": map[string]uint64{"punch_ok": successes.Load(), "punch_failed": failures.Load(), "invalid_reports": invalidReports.Load()}})
}
