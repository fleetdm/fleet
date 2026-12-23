//go:build darwin || windows || linux

package entratoken

import (
	"fmt"
	"strings"
)

// tokenFromOutput returns the ID token the entra-device-token command printed as its last line.
// A failure is explained with stderr's last line only, because stdout can carry a token.
func tokenFromOutput(stdout, stderr string) (string, error) {
	token := lastLine(stdout)
	if strings.Count(token, ".") != 2 || strings.ContainsAny(token, " \t{") {
		return "", fmt.Errorf("run entra-device-token: unexpected output: %s", lastLine(stderr))
	}
	return token, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
