// SPDX-License-Identifier: AGPL-3.0-only
package natneg

import (
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReportVerdicts(t *testing.T) {
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := NATNEGSession{Clients: map[byte]*NATNEGClient{1: {Index: 1, ConnectingIndex: 2, Result: map[byte]byte{}}, 2: {Index: 2, ConnectingIndex: 1, Result: map[byte]byte{}}}}
	before := successes.Load()
	buf := []byte{0, 1, 1, 0, 0, 0, 0, 0, 0}
	s.handleReport(c, c.LocalAddr(), buf, "test", 3)
	s.handleReport(c, c.LocalAddr(), buf, "test", 3)
	if successes.Load() != before+1 {
		t.Fatal("duplicate report counted")
	}
	key := strings.Repeat("x", 32)
	t.Setenv("WFC_DIAGNOSTICS_KEY", key)
	r := httptest.NewRequest("GET", "/internal/network", nil)
	w := httptest.NewRecorder()
	Network(w, r)
	if w.Code != 404 {
		t.Fatal("unauthorized")
	}
	r.Header.Set("Authorization", "Bearer "+key)
	w = httptest.NewRecorder()
	Network(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "punch_ok") || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Fatal(w.Body.String())
	}
}
