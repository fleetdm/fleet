// Command example_table is a standalone osquery extension that serves the
// example_table table.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"time"

	"example.com/example_table/example_table"
	"github.com/osquery/osquery-go"
	"github.com/osquery/osquery-go/plugin/table"
)

var (
	socket   = flag.String("socket", "", "Path to osquery's extensions socket")
	timeout  = flag.Int("timeout", 3, "Seconds to wait for osquery")
	interval = flag.Int("interval", 3, "Seconds between connectivity checks")
	// osquery passes --verbose when it is verbose itself. Without this flag, flag.Parse exits and
	// the table never registers.
	_ = flag.Bool("verbose", false, "Accepted for compatibility with osquery")
)

func main() {
	flag.Parse()
	if *socket == "" {
		log.Fatal("missing --socket: osquery starts this program, it isn't run by hand")
	}

	server, err := osquery.NewExtensionManagerServer(
		example_table.TableName,
		*socket,
		osquery.ServerTimeout(time.Duration(*timeout)*time.Second),
		osquery.ServerPingInterval(time.Duration(*interval)*time.Second),
	)
	if err != nil {
		log.Fatalf("creating extension: %s", err)
	}
	server.RegisterPlugin(table.NewPlugin(example_table.TableName, example_table.Columns(), recoverPanics(example_table.Generate)))
	if err := server.Run(); err != nil {
		log.Fatal(err)
	}
}

// recoverPanics fails the query instead of the process: osquery-go doesn't recover panics.
func recoverPanics(generate table.GenerateFunc) table.GenerateFunc {
	return func(ctx context.Context, q table.QueryContext) (rows []map[string]string, err error) {
		defer func() {
			if r := recover(); r != nil {
				rows, err = nil, fmt.Errorf("panic: %v", r)
			}
		}()
		return generate(ctx, q)
	}
}
