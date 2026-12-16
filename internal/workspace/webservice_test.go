package workspace

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/plan"
)

func TestWebServiceGolden(t *testing.T) {
	for _, tc := range []struct {
		name, socket string
		graphical    bool
	}{{"default", "", false}, {"socket", "work", false}, {"graphical", "", true}} {
		acts := WebServiceActions(testSelf, tc.socket, testUnitDir, 7878, tc.graphical, `/home/u/.npm-global/bin:/usr/bin:/odd "q" 100%\x`)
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
		if WebServiceActions(bad.self, bad.socket, testUnitDir, bad.port, false, "") != nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if WebServiceActions(testSelf, "", testUnitDir, 7878, false, "/bin\nExecStartPre=/x") != nil {
		t.Error("a PATH with a newline was accepted")
	}
	acts := WebServiceActions(testSelf, "", testUnitDir, 7878, false, `/a "b" 5%\c:/usr/bin`)
	if got := UnitPath(string(fileContent(t, acts, WebUnit))); got != `/a "b" 5%\c:/usr/bin` {
		t.Errorf("round trip: %q", got)
	}
	if got := UnitPath(string(fileContent(t, WebServiceActions(testSelf, "", testUnitDir, 7878, false, ""), WebUnit))); got != "" {
		t.Errorf("no PATH: %q", got)
	}
}
