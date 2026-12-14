package workspace

import (
	"testing"

	"github.com/mrqwer/cairn/internal/plan"
)

func TestWebServiceGolden(t *testing.T) {
	for _, tc := range []struct {
		name, socket string
		graphical    bool
	}{{"default", "", false}, {"socket", "work", false}, {"graphical", "", true}} {
		acts := WebServiceActions(testSelf, tc.socket, testUnitDir, 7878, tc.graphical)
		golden(t, "cairn-web."+tc.name+".service.golden", fileContent(t, acts, WebUnit))
		for i, a := range acts {
			if err := plan.CheckUserAction(a); err != nil {
				t.Errorf("%s: action %d rejected: %v", tc.name, i, err)
			}
		}
	}
	for _, bad := range []struct {
		self, socket string
		port         int
	}{{"cairn", "", 7878}, {testSelf, "-x", 7878}, {testSelf, "", 0}, {testSelf, "", 70000}} {
		if WebServiceActions(bad.self, bad.socket, testUnitDir, bad.port, false) != nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
