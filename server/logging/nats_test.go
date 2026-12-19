package logging

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang/snappy"
	"github.com/klauspost/compress/zstd"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

const (
	natsTestLogCount      = 2
	natsTestDirectSubject = "test.logs.direct"
	natsTestStreamSubject = "test.logs.stream"
	natsTestStreamName    = "test-logs-stream"
	natsTestTimeout       = 5 * time.Second
)

// makeNatsClient creates a new NATS client.
func makeNatsClient(t *testing.T, url string) *nats.Conn {
	t.Helper()

	// Connect to the NATS server, in order to receive logs.
	nc, err := nats.Connect(url)

	// Ensure the NATS connection was created successfully.
	require.NoError(t, err)

	// Return the NATS connection.
	return nc
}

// makeNatsServer creates a new NATS server.
func makeNatsServer(t *testing.T) *server.Server {
	t.Helper()

	// Define the NATS server options, allowing the server to use a random port.
	opts := &server.Options{
		Host:      "127.0.0.1",
		Port:      -1,
		JetStream: true,
	}

	// Create the NATS server.
	ns, err := server.NewServer(opts)

	// Ensure the NATS server was created successfully.
	require.NoError(t, err)

	// Start the NATS server.
	go ns.Start()

	// Ensure the NATS server is ready for connections within 5 seconds.
	require.True(t, ns.ReadyForConnections(natsTestTimeout))

	// Return the NATS server.
	return ns
}

// makeNatsLogs creates test logs.
func makeNatsLogs(t *testing.T) []json.RawMessage {
	t.Helper()

	var logs []json.RawMessage

	for i := range natsTestLogCount {
		logs = append(logs,
			json.RawMessage(fmt.Sprintf(`{"foo":"bar %d"}`, i)),
		)
	}

	return logs
}

// natsWaitOrTimeout waits for the WaitGroup with a timeout to prevent
// tests from hanging indefinitely if messages are lost.
func natsWaitOrTimeout(t *testing.T, wg *sync.WaitGroup, timeout time.Duration) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("timed out waiting for NATS messages")
	}
}

func TestNatsLogRouter(t *testing.T) {
	// Define an abbreviated test query result.
	testLog := json.RawMessage(`{
		"action": "snapshot",
		"decorations": {
		  "host_uuid": "85c1244f-9176-2445-8ceb-d6569dc1b417",
		  "hostname": "testhostname"
		},
		"epoch": 0,
		"hostIdentifier": "2d3b4dfc-9c1b-4617-ab07-c04dd3a754f0",
		"name": "pack/Global/testquery",
		"numerics": false,
		"snapshot": []
	}`)

	t.Run("Constant", func(t *testing.T) {
		router, err := newNatsConstantRouter("test.logs")

		require.NoError(t, err)

		subject, err := router.Route(testLog)

		require.NoError(t, err)
		require.Equal(t, "test.logs", subject)
	})

	t.Run("Template", func(t *testing.T) {
		template := "test.logs.{log.name | split('/') | last()}.{log.decorations.hostname}.{log.epoch}.{log.numerics}"

		router, err := newNatsTemplateRouter(template)

		require.NoError(t, err)
		require.Len(t, router.pr, 4)

		subject, err := router.Route(testLog)

		require.NoError(t, err)
		require.Equal(t, "test.logs.testquery.testhostname.0.false", subject)
	})

	t.Run("TemplateInvalidExpr", func(t *testing.T) {
		template := "test.logs.{log.name | invalidFunction()}"

		_, err := newNatsTemplateRouter(template)

		require.Error(t, err)
	})
}

func TestNatsLogWriter(t *testing.T) {
	// Create the NATS server and connection.
	ns := makeNatsServer(t)
	nc := makeNatsClient(t, ns.ClientURL())

	// Ensure the NATS server is shutdown when the test is done.
	defer ns.Shutdown()

	// Ensure the NATS connection is closed when the test is done.
	defer nc.Close()

	t.Run("Direct", func(t *testing.T) {
		// Create a wait group to track outstanding logs.
		var wg sync.WaitGroup

		expected := makeNatsLogs(t)
		received := []json.RawMessage{}

		// Add the number of expected logs to the wait group.
		wg.Add(len(expected))

		// Subscribe to the NATS subject.
		_, err := nc.Subscribe(natsTestDirectSubject, func(m *nats.Msg) {
			received = append(received, m.Data)

			wg.Done()
		})

		// Ensure the subscription was created successfully.
		require.NoError(t, err)

		// Flush to ensure the subscription is registered on the server
		// before the writer publishes on its own connection.
		require.NoError(t, nc.Flush())

		// Create the NATS log writer, specifying that the logs should be
		// published directly to the NATS subject, without using JetStream.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject,
			"",
			"",
			"",
			"",
			"",
			"",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Write the expected logs to the NATS log writer, and ensure it succeeds.
		require.NoError(t, writer.Write(t.Context(), expected))

		// Wait for all logs to be received.
		natsWaitOrTimeout(t, &wg, natsTestTimeout)

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, expected, received)
	})

	t.Run("DirectInvalidJson", func(t *testing.T) {
		var lock sync.Mutex
		var seen int

		// Subscribe to the NATS subject to count received messages.
		_, err := nc.Subscribe(natsTestDirectSubject+".invalid", func(m *nats.Msg) {
			lock.Lock()
			seen++
			lock.Unlock()
		})

		// Ensure the subscription was created successfully.
		require.NoError(t, err)

		// Create the NATS log writer with a template subject that requires
		// parsing the JSON to route the message.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject+".invalid.{log.name}",
			"",
			"",
			"",
			"",
			"",
			"",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Attempt to write invalid JSON logs.
		invalidLogs := []json.RawMessage{
			json.RawMessage(`{invalid json`),
			json.RawMessage(`not json at all`),
			json.RawMessage(`{"incomplete": `),
		}

		// Invalid JSON can never be routed, so it must not fail the batch.
		require.NoError(t, writer.Write(t.Context(), invalidLogs))

		// Ensure no messages were received.
		lock.Lock()
		require.Equal(t, 0, seen)
		lock.Unlock()
	})

	t.Run("Stream", func(t *testing.T) {
		ctx := t.Context()

		// Create the JetStream context.
		js, err := jetstream.New(nc)

		require.NoError(t, err)

		// Create the in-memory stream.
		st, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     natsTestStreamName,
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{natsTestStreamSubject},
		})

		require.NoError(t, err)

		// Create the NATS log writer, specifying that the logs should be
		// published to the JetStream stream.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestStreamSubject,
			"",
			"",
			"",
			"",
			"",
			"",
			true,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		expected := makeNatsLogs(t)
		received := []json.RawMessage{}

		// Write the expected logs to the NATS log writer, and ensure it succeeds.
		require.NoError(t, writer.Write(ctx, expected))

		// Get the messages from the JetStream stream.
		for n := range uint64(len(expected)) {
			msg, err := st.GetMsg(ctx, n+1)

			require.NoError(t, err)

			received = append(received, msg.Data)
		}

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, expected, received)
	})

	t.Run("StreamInvalidJson", func(t *testing.T) {
		ctx := t.Context()

		// Create the JetStream context.
		js, err := jetstream.New(nc)

		require.NoError(t, err)

		// Create the in-memory stream for invalid JSON tests.
		st, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     natsTestStreamName + "-invalid",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{natsTestStreamSubject + ".invalid.*"},
		})

		require.NoError(t, err)

		// Create the NATS log writer with a template subject that requires
		// parsing the JSON to route the message.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestStreamSubject+".invalid.{log.name}",
			"",
			"",
			"",
			"",
			"",
			"",
			true,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Attempt to write invalid JSON logs.
		invalidLogs := []json.RawMessage{
			json.RawMessage(`{invalid json`),
			json.RawMessage(`not json at all`),
			json.RawMessage(`{"incomplete": `),
		}

		// Invalid JSON can never be routed, so it must not fail the batch.
		require.NoError(t, writer.Write(ctx, invalidLogs))

		// Verify that the stream has no messages.
		info, err := st.Info(ctx)

		require.NoError(t, err)
		require.Equal(t, uint64(0), info.State.Msgs)
	})

	t.Run("DirectGzipCompression", func(t *testing.T) {
		// Create a wait group to track outstanding logs.
		var wg sync.WaitGroup

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Add the number of expected logs to the wait group.
		wg.Add(len(exp))

		// Subscribe to the NATS subject.
		_, err := nc.Subscribe(natsTestDirectSubject+".gzip", func(m *nats.Msg) {
			// Verify the Content-Encoding header is set.
			require.Equal(t, "gzip", m.Header.Get("Content-Encoding"))

			// Decompress the message data.
			gr, err := gzip.NewReader(bytes.NewReader(m.Data))

			require.NoError(t, err)

			decompressed, err := io.ReadAll(gr)

			require.NoError(t, err)
			require.NoError(t, gr.Close())

			act = append(act, decompressed)

			wg.Done()
		})

		// Ensure the subscription was created successfully.
		require.NoError(t, err)

		// Flush to ensure the subscription is registered on the server
		// before the writer publishes on its own connection.
		require.NoError(t, nc.Flush())

		// Create the NATS log writer with gzip compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject+".gzip",
			"",
			"",
			"",
			"",
			"",
			"gzip",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(t.Context(), exp))

		// Wait for all logs to be received.
		natsWaitOrTimeout(t, &wg, natsTestTimeout)

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("StreamGzipCompression", func(t *testing.T) {
		ctx := t.Context()

		// Create the JetStream context.
		js, err := jetstream.New(nc)

		require.NoError(t, err)

		// Create the in-memory stream.
		st, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     natsTestStreamName + "-gzip",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{natsTestStreamSubject + ".gzip"},
		})

		require.NoError(t, err)

		// Create the NATS log writer with gzip compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestStreamSubject+".gzip",
			"",
			"",
			"",
			"",
			"",
			"gzip",
			true,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(ctx, exp))

		// Get the messages from the JetStream stream.
		for n := range uint64(len(exp)) {
			msg, err := st.GetMsg(ctx, n+1)

			require.NoError(t, err)

			// Verify the Content-Encoding header is set.
			require.Equal(t, "gzip", msg.Header.Get("Content-Encoding"))

			// Decompress the message data.
			gr, err := gzip.NewReader(bytes.NewReader(msg.Data))

			require.NoError(t, err)

			decompressed, err := io.ReadAll(gr)

			require.NoError(t, err)
			require.NoError(t, gr.Close())

			act = append(act, decompressed)
		}

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("DirectSnappyCompression", func(t *testing.T) {
		// Create a wait group to track outstanding logs.
		var wg sync.WaitGroup

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Add the number of expected logs to the wait group.
		wg.Add(len(exp))

		// Subscribe to the NATS subject.
		_, err := nc.Subscribe(natsTestDirectSubject+".snappy", func(m *nats.Msg) {
			// Verify the Content-Encoding header is set.
			require.Equal(t, "snappy", m.Header.Get("Content-Encoding"))

			// Decompress the message data.
			decompressed, err := snappy.Decode(nil, m.Data)

			require.NoError(t, err)

			act = append(act, decompressed)

			wg.Done()
		})

		// Ensure the subscription was created successfully.
		require.NoError(t, err)

		// Flush to ensure the subscription is registered on the server
		// before the writer publishes on its own connection.
		require.NoError(t, nc.Flush())

		// Create the NATS log writer with snappy compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject+".snappy",
			"",
			"",
			"",
			"",
			"",
			"snappy",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(t.Context(), exp))

		// Wait for all logs to be received.
		natsWaitOrTimeout(t, &wg, natsTestTimeout)

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("DirectZstdCompression", func(t *testing.T) {
		// Create a wait group to track outstanding logs.
		var wg sync.WaitGroup

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Add the number of expected logs to the wait group.
		wg.Add(len(exp))

		// Subscribe to the NATS subject.
		_, err := nc.Subscribe(natsTestDirectSubject+".zstd", func(m *nats.Msg) {
			// Verify the Content-Encoding header is set.
			require.Equal(t, "zstd", m.Header.Get("Content-Encoding"))

			// Decompress the message data.
			zr, err := zstd.NewReader(bytes.NewReader(m.Data))

			require.NoError(t, err)

			decompressed, err := io.ReadAll(zr)

			require.NoError(t, err)

			zr.Close()

			act = append(act, decompressed)

			wg.Done()
		})

		// Ensure the subscription was created successfully.
		require.NoError(t, err)

		// Flush to ensure the subscription is registered on the server
		// before the writer publishes on its own connection.
		require.NoError(t, nc.Flush())

		// Create the NATS log writer with zstd compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject+".zstd",
			"",
			"",
			"",
			"",
			"",
			"zstd",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(t.Context(), exp))

		// Wait for all logs to be received.
		natsWaitOrTimeout(t, &wg, natsTestTimeout)

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("StreamSnappyCompression", func(t *testing.T) {
		ctx := t.Context()

		// Create the JetStream context.
		js, err := jetstream.New(nc)

		require.NoError(t, err)

		// Create the in-memory stream.
		st, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     natsTestStreamName + "-snappy",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{natsTestStreamSubject + ".snappy"},
		})

		require.NoError(t, err)

		// Create the NATS log writer with snappy compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestStreamSubject+".snappy",
			"",
			"",
			"",
			"",
			"",
			"snappy",
			true,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(ctx, exp))

		// Get the messages from the JetStream stream.
		for n := range uint64(len(exp)) {
			msg, err := st.GetMsg(ctx, n+1)

			require.NoError(t, err)

			// Verify the Content-Encoding header is set.
			require.Equal(t, "snappy", msg.Header.Get("Content-Encoding"))

			// Decompress the message data.
			decompressed, err := snappy.Decode(nil, msg.Data)

			require.NoError(t, err)

			act = append(act, decompressed)
		}

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("StreamZstdCompression", func(t *testing.T) {
		ctx := t.Context()

		// Create the JetStream context.
		js, err := jetstream.New(nc)

		require.NoError(t, err)

		// Create the in-memory stream.
		st, err := js.CreateStream(ctx, jetstream.StreamConfig{
			Name:     natsTestStreamName + "-zstd",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{natsTestStreamSubject + ".zstd"},
		})

		require.NoError(t, err)

		// Create the NATS log writer with zstd compression enabled.
		writer, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestStreamSubject+".zstd",
			"",
			"",
			"",
			"",
			"",
			"zstd",
			true,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		require.NoError(t, err)

		exp := makeNatsLogs(t)
		act := []json.RawMessage{}

		// Write the expected logs to the NATS log writer, and ensure it
		// succeeds.
		require.NoError(t, writer.Write(ctx, exp))

		// Get the messages from the JetStream stream.
		for n := range uint64(len(exp)) {
			msg, err := st.GetMsg(ctx, n+1)

			require.NoError(t, err)

			// Verify the Content-Encoding header is set.
			require.Equal(t, "zstd", msg.Header.Get("Content-Encoding"))

			// Decompress the message data.
			zr, err := zstd.NewReader(bytes.NewReader(msg.Data))

			require.NoError(t, err)

			decompressed, err := io.ReadAll(zr)

			require.NoError(t, err)

			zr.Close()

			act = append(act, decompressed)
		}

		// Ensure the received logs are equal to the expected logs.
		require.Equal(t, exp, act)
	})

	t.Run("InvalidCompressionAlgorithm", func(t *testing.T) {
		// Attempt to create a NATS log writer with an invalid compression
		// algorithm.
		_, err := NewNatsLogWriter(
			t.Context(),
			ns.ClientURL(),
			natsTestDirectSubject,
			"",
			"",
			"",
			"",
			"",
			"invalid",
			false,
			natsTestTimeout,
			slog.New(slog.DiscardHandler),
		)

		// Ensure an error is returned.
		require.Error(t, err)
		require.Contains(t, err.Error(), "unsupported compression algorithm")
	})
}

func TestNatsLogWriterUndeliverable(t *testing.T) {
	ns := makeNatsServer(t)
	defer ns.Shutdown()

	nc := makeNatsClient(t, ns.ClientURL())
	defer nc.Close()

	js, err := jetstream.New(nc)
	require.NoError(t, err)

	newWriter := func(t *testing.T, url, subject, compression string, useJetStream bool, timeout time.Duration) (*natsLogWriter, *bytes.Buffer) {
		var logged bytes.Buffer

		writer, err := NewNatsLogWriter(
			t.Context(),
			url,
			subject,
			"",
			"",
			"",
			"",
			"",
			compression,
			useJetStream,
			timeout,
			slog.New(slog.NewJSONHandler(&logged, nil)),
		)
		require.NoError(t, err)
		t.Cleanup(writer.client.Close)

		return writer, &logged
	}

	type droppedLine struct {
		Level   string `json:"level"`
		Err     string `json:"err"`
		Subject string `json:"subject"`
		Size    int    `json:"size"`
		Log     string `json:"log"`
	}

	parseDropped := func(t *testing.T, logged *bytes.Buffer) []droppedLine {
		var lines []droppedLine
		for dec := json.NewDecoder(logged); dec.More(); {
			var line droppedLine
			require.NoError(t, dec.Decode(&line))
			lines = append(lines, line)
		}
		return lines
	}

	// Random enough that compression can't bring it under the server's payload limit.
	incompressible := make([]byte, 2*int(nc.MaxPayload()))
	_, _ = rand.Read(incompressible)

	oversized := fmt.Sprintf(`{"name":"ok","data":"%x"}`, incompressible)
	longName := strings.Repeat("long name ", 100)

	// Fleet's own log only gets the start of long host data.
	excerpt := func(s string) string {
		if len(s) > 100 {
			return s[:100] + "..."
		}
		return s
	}

	cases := []struct {
		name        string
		compression string
		log         string
		err         string
		subject     string
	}{
		{"SpaceInSubject", "", `{"name":"Uptime check"}`, nats.ErrBadSubject.Error(), "Uptime check"},
		{"LongSubject", "", `{"name":"` + longName + `"}`, nats.ErrBadSubject.Error(), longName},
		{"Oversized", "", oversized, nats.ErrMaxPayload.Error(), "ok"},
		{"OversizedCompressed", "gzip", oversized, nats.ErrMaxPayload.Error(), "ok"},
		{"NotAnObject", "", `["status"]`, "failed to parse log: json: cannot unmarshal array into Go value of type map[string]interface {}", ""},
		{"ObjectInSubject", "", `{"name":{"user":"secret"}}`, "expected string, got map[string]interface {}", ""},
	}

	for _, useJetStream := range []bool{false, true} {
		for _, c := range cases {
			name := "Direct" + c.name
			if useJetStream {
				name = "Stream" + c.name
			}

			t.Run(name, func(t *testing.T) {
				if useJetStream {
					_, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
						Name:     name,
						Storage:  jetstream.MemoryStorage,
						Subjects: []string{name + ".>"},
					})
					require.NoError(t, err)
				}

				sub, err := nc.SubscribeSync(name + ".>")
				require.NoError(t, err)
				require.NoError(t, nc.Flush())

				writer, logged := newWriter(t, ns.ClientURL(), name+".{log.name}", c.compression, useJetStream, natsTestTimeout)

				require.NoError(t, writer.Write(t.Context(), []json.RawMessage{
					json.RawMessage(`{"name":"before"}`),
					json.RawMessage(c.log),
					json.RawMessage(`{"name":"after"}`),
				}))

				// Both logs around the undeliverable one arrive, once each.
				for _, subject := range []string{name + ".before", name + ".after"} {
					msg, err := sub.NextMsg(natsTestTimeout)
					require.NoError(t, err)
					require.Equal(t, subject, msg.Subject)
				}
				require.NoError(t, nc.Flush())
				pending, _, err := sub.Pending()
				require.NoError(t, err)
				require.Zero(t, pending)

				expectedSubject := c.subject
				if expectedSubject != "" {
					expectedSubject = excerpt(name + "." + c.subject)
				}
				require.Equal(t, []droppedLine{{
					Level:   "ERROR",
					Err:     c.err,
					Subject: expectedSubject,
					Size:    len(c.log),
					Log:     excerpt(c.log),
				}}, parseDropped(t, logged))
			})
		}

		t.Run(fmt.Sprintf("ConnectionClosed/jetstream=%t", useJetStream), func(t *testing.T) {
			writer, logged := newWriter(t, ns.ClientURL(), "closed.{log.name}", "", useJetStream, natsTestTimeout)
			writer.client.Close()

			// The host resends the whole batch, so nothing was dropped yet.
			require.Error(t, writer.Write(t.Context(), []json.RawMessage{
				json.RawMessage(`{"name":"Uptime check"}`),
				json.RawMessage(`{"name":"ok"}`),
			}))
			require.Empty(t, parseDropped(t, logged))
		})

		// While the client reconnects, it buffers what it publishes, so only the flush fails.
		t.Run(fmt.Sprintf("ServerDown/jetstream=%t", useJetStream), func(t *testing.T) {
			ns := makeNatsServer(t)
			defer ns.Shutdown()

			writer, logged := newWriter(t, ns.ClientURL(), "down.{log.name}", "", useJetStream, 200*time.Millisecond)
			ns.Shutdown()
			require.Eventually(t, writer.client.IsReconnecting, natsTestTimeout, time.Millisecond)

			require.Error(t, writer.Write(t.Context(), []json.RawMessage{
				json.RawMessage(`{"name":"Uptime check"}`),
				json.RawMessage(`{"name":"ok"}`),
			}))
			require.Empty(t, parseDropped(t, logged))
		})
	}

	t.Run("SameSubjectTwice", func(t *testing.T) {
		writer, logged := newWriter(t, ns.ClientURL(), "twice.{log.name}", "", false, natsTestTimeout)

		require.NoError(t, writer.Write(t.Context(), []json.RawMessage{
			json.RawMessage(`{"name":"Uptime check","unixTime":1}`),
			json.RawMessage(`{"name":"Uptime check","unixTime":2}`),
		}))
		require.Len(t, parseDropped(t, logged), 2)
	})

	t.Run("LongErrorIsShortened", func(t *testing.T) {
		writer, logged := newWriter(t, ns.ClientURL(), "long.{string(int(log.name))}", "", false, natsTestTimeout)

		require.NoError(t, writer.Write(t.Context(), []json.RawMessage{
			json.RawMessage(`{"name":"` + longName + `"}`),
		}))
		lines := parseDropped(t, logged)
		require.Len(t, lines, 1)
		require.Equal(t, excerpt("invalid operation: int("+longName), lines[0].Err)
	})

	t.Run("CompressedUnderTheLimit", func(t *testing.T) {
		sub, err := nc.SubscribeSync("compressed.ok")
		require.NoError(t, err)
		require.NoError(t, nc.Flush())

		writer, logged := newWriter(t, ns.ClientURL(), "compressed.{log.name}", "gzip", false, natsTestTimeout)

		require.NoError(t, writer.Write(t.Context(), []json.RawMessage{
			json.RawMessage(`{"name":"ok","data":"` + strings.Repeat("a", 2*int(nc.MaxPayload())) + `"}`),
		}))
		_, err = sub.NextMsg(natsTestTimeout)
		require.NoError(t, err)
		require.Empty(t, parseDropped(t, logged))
	})
}
