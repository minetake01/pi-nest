package serve

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/minetake01/pod-harness/backend/internal/trust"
)

func TestADeviceIsToldTheReasonAndAProgramIsNot(t *testing.T) {
	for role, told := range map[string]bool{trust.RoleGUI: true, trust.RoleNode: true, RoleTool: false} {
		logged := ""
		mux := Mux(Routes{"/x": {"GET": {Roles: Anyone, Handle: func(*Call) error { return errors.New("the disk is full") }}}},
			func(*http.Request) (Principal, error) { return Principal{Role: role}, nil },
			func(_ string, args ...any) { logged += args[0].(error).Error() })
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "the disk is full") != told || logged != "the disk is full" {
			t.Errorf("%s: %d %s, logged %q", role, w.Code, w.Body, logged)
		}
	}
}
