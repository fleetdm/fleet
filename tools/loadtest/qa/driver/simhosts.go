package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// simHostsService prefixes the names of the ECS services that run the simulated hosts (osquery_perf_0, …). Every
// task of theirs runs the same number of hosts.
const simHostsService = "osquery_perf"

// simHostTasks is what ECS knows about the tasks that run the simulated hosts.
type simHostTasks struct {
	running map[string]int // by service
	stopped []stoppedTask  // in the window, oldest first
}

type stoppedTask struct {
	service string
	at      time.Time
	reason  string
}

// simHostTasks reads the simulated-host tasks ECS keeps running and those that stopped in [from, to). ECS keeps stopped
// tasks for about an hour.
func (a *awsSources) simHostTasks(ctx context.Context, from, to time.Time) (simHostTasks, error) {
	st := simHostTasks{running: map[string]int{}}
	service := func(t ecstypes.Task) (string, bool) {
		s, ok := strings.CutPrefix(aws.ToString(t.Group), "service:")
		return s, ok && strings.HasPrefix(s, simHostsService)
	}
	running, err := a.tasks(ctx, "", ecstypes.DesiredStatusRunning)
	if err != nil {
		return st, err
	}
	for _, t := range running {
		if s, ok := service(t); ok {
			st.running[s]++
		}
	}
	stopped, err := a.tasks(ctx, "", ecstypes.DesiredStatusStopped)
	if err != nil {
		return st, err
	}
	for _, t := range stopped {
		at := t.StoppedAt
		if at == nil {
			at = t.StoppingAt
		}
		s, ok := service(t)
		if !ok || at == nil || at.Before(from) || !at.Before(to) {
			continue
		}
		reason := strings.TrimPrefix(aws.ToString(t.StoppedReason), "Service "+s+": ")
		st.stopped = append(st.stopped, stoppedTask{service: s, at: *at, reason: strings.Join(strings.Fields(reason), " ")})
	}
	slices.SortFunc(st.stopped, func(a, b stoppedTask) int { return a.at.Compare(b.at) })
	return st, nil
}

// explainDrop says which stopped tasks account for a drop of drop percent of the online hosts, and the biggest drop they
// account for: their share of the hosts plus slack percent, the count's normal wobble. It returns "" when they don't:
// none stopped, or more hosts are gone than that, so Fleet may be losing hosts as well.
func (st simHostTasks) explainDrop(drop, slack float64, now time.Time) (string, float64) {
	stops := map[string]int{}
	last := map[string]stoppedTask{}
	for _, t := range st.stopped {
		stops[t.service]++
		last[t.service] = t
	}
	total := 0
	services := maps.Clone(st.running)
	for s := range stops {
		services[s] = max(services[s], 1) // the replacement may not be there yet
	}
	for _, n := range services {
		total += n
	}
	// However often a service's tasks stopped, count one task: a crash loop stops the same one again and again.
	lost := len(stops)
	if lost == 0 {
		return "", 0
	}
	upTo := 100*float64(lost)/float64(total) + slack
	if drop > upTo {
		return "", 0
	}
	parts := make([]string, 0, lost)
	for _, s := range slices.Sorted(maps.Keys(last)) {
		t := last[s]
		part := s
		if n := stops[s]; n > 1 {
			part += fmt.Sprintf(" %d times, last", n)
		}
		part += fmt.Sprintf(" %d min ago", int(now.Sub(t.at).Minutes()))
		if t.reason != "" {
			part += " (" + t.reason + ")"
		}
		parts = append(parts, part)
	}
	return fmt.Sprintf("%d of the %d tasks that run the simulated hosts stopped: %s", lost, total, strings.Join(parts, ", ")), upTo
}
