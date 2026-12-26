package host

import (
	"os"
	"strconv"
	"strings"
)

// procStart is the start time of pid in clock ticks since boot (field 22
// of /proc/<pid>/stat), or "".
func procStart(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')') // the name may hold spaces and parens
	if i < 0 {
		return ""
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 { // f[0] is field 3 (state)
		return ""
	}
	return f[19]
}
