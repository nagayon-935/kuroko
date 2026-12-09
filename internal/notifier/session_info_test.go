package notifier

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNotificationsCarrySessionDetails(t *testing.T) {
	info := SessionInfo{
		Args:      []string{"ssh", "edgeSW04"},
		Target:    "edgeSW04",
		Address:   "10.70.72.247",
		User:      "netops",
		Operator:  "ryu",
		SessionID: "01JF3K8Q7V2M9X4T6N0B5C1D2E",
		Case:      "INC-482",
	}
	always := []string{"edgeSW04", "10.70.72.247", "Operator", "ryu", "Session", info.SessionID, "Case", info.Case}

	tests := []struct {
		name        string
		typ         string
		includeArgs bool
		wantUser    bool
	}{
		{"discord default", "discord", false, false},
		{"discord include args", "discord", true, true},
		{"slack default", "slack", false, false},
		{"slack include args", "slack", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(b))
			}))
			defer srv.Close()
			logPath := filepath.Join(t.TempDir(), "s.log")
			if err := os.WriteFile(logPath, []byte("x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			n := New(Config{Type: tt.typ, WebhookURL: srv.URL, IncludeArgs: tt.includeArgs})

			// Act
			if err := n.NotifyStart(info); err != nil {
				t.Fatal(err)
			}
			if err := n.NotifyEnd(info, logPath, 0, time.Second); err != nil {
				t.Fatal(err)
			}

			// Assert
			if len(bodies) != 2 {
				t.Fatalf("got %d requests, want 2", len(bodies))
			}
			for i, body := range bodies {
				for _, want := range always {
					if !strings.Contains(body, want) {
						t.Errorf("request %d lacks %q: %s", i, want, body)
					}
				}
				if got := strings.Contains(body, "netops"); got != tt.wantUser {
					t.Errorf("request %d: login user present = %t, want %t: %s", i, got, tt.wantUser, body)
				}
			}
		})
	}
}

func TestDetailsSkipEmptyValues(t *testing.T) {
	// Arrange
	cfg := Config{IncludeArgs: true}

	// Act
	got := cfg.details(SessionInfo{Args: []string{"bash"}, Operator: "ryu"})

	// Assert
	if len(got) != 1 || got[0] != (detail{"Operator", "ryu"}) {
		t.Errorf("details = %+v, want only Operator", got)
	}
}

func TestDetailsCleanSessionAndCase(t *testing.T) {
	info := SessionInfo{SessionID: "id\n123", Case: "INC`42"}
	want := []detail{{"Session", "id123"}, {"Case", "INC'42"}}
	if got := (Config{}).details(info); !slices.Equal(got, want) {
		t.Errorf("details = %+v, want %+v", got, want)
	}
}

func TestCleanDetail(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain", "edgeSW04", "edgeSW04"},
		{"backtick cannot close the code span", "a`b", "a'b"},
		{"control characters dropped", "a\nb\x1b[31mc", "ab[31mc"},
		{"trimmed", "  host  ", "host"},
		{"bounded", strings.Repeat("x", maxDetailRunes+5), strings.Repeat("x", maxDetailRunes) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanDetail(tt.in); got != tt.want {
				t.Errorf("cleanDetail(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
