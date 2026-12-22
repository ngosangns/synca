package cli

import (
	"os/exec"
	"runtime"
	"strings"

	"github.com/ngosangns/synca/go/internal/core"
	"github.com/ngosangns/synca/go/internal/logx"
)

// doctorPreference reads the Swift app's defaults first, then the GPUI app's
// domain when the key is absent. Failure or malformed data means no preference.
func doctorPreference() []core.AgentKind {
	if runtime.GOOS != "darwin" {
		return nil
	}
	for _, domain := range []string{"synca-app", "com.ngosangns.synca"} {
		output, err := exec.Command("defaults", "read", domain, "synca.disabledProviders").Output()
		if err != nil {
			logx.Debug("doctor preference unavailable", "domain", domain, "err", err)
			continue
		}
		disabled, ok := parseDisabledProviders(string(output))
		if !ok {
			logx.Debug("doctor preference malformed", "domain", domain)
			return nil
		}
		if len(disabled) == 0 {
			return nil
		}
		enabled := make([]core.AgentKind, 0)
		for _, agent := range core.AllAgents() {
			if agent == core.AgentAgents {
				continue
			}
			if !disabled[agent.String()] {
				enabled = append(enabled, agent)
			}
		}
		logx.Debug("doctor preference applied", "domain", domain, "agents", len(enabled))
		return enabled
	}
	return nil
}

func parseDisabledProviders(output string) (map[string]bool, bool) {
	text := strings.TrimSpace(output)
	if !strings.HasPrefix(text, "(") || !strings.HasSuffix(text, ")") {
		return nil, false
	}
	disabled := make(map[string]bool)
	for _, line := range strings.Split(text[1:len(text)-1], "\n") {
		value := strings.TrimSpace(strings.TrimSpace(line))
		value = strings.TrimSpace(strings.TrimSuffix(value, ","))
		value = strings.Trim(value, `"`)
		for _, agent := range core.AllAgents() {
			if agent != core.AgentAgents && value == agent.String() {
				disabled[value] = true
			}
		}
	}
	return disabled, true
}
