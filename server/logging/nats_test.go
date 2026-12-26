package logging

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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

func TestNatsLogWriterStreamAcks(t *testing.T) {
	newWriter := func(t *testing.T, url, subject string) *natsLogWriter {
		writer, err := NewNatsLogWriter(
			t.Context(),
			url,
			subject,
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
		t.Cleanup(writer.client.Close)

		return writer
	}

	ns := makeNatsServer(t)
	defer ns.Shutdown()

	nc := makeNatsClient(t, ns.ClientURL())
	defer nc.Close()

	js, err := jetstream.New(nc)
	require.NoError(t, err)

	t.Run("FullStream", func(t *testing.T) {
		cfg := jetstream.StreamConfig{
			Name:     "full",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{"full"},
			MaxMsgs:  1,
			Discard:  jetstream.DiscardNew,
		}
		st, err := js.CreateStream(t.Context(), cfg)
		require.NoError(t, err)

		writer := newWriter(t, ns.ClientURL(), "full")
		first := []json.RawMessage{json.RawMessage(`{"name":"first"}`)}
		second := []json.RawMessage{json.RawMessage(`{"name":"second"}`)}

		require.NoError(t, writer.Write(t.Context(), first))
		require.ErrorContains(t, writer.Write(t.Context(), second), "maximum messages exceeded")

		// The host still has the log, so it arrives once the stream has room.
		cfg.MaxMsgs = -1
		_, err = js.UpdateStream(t.Context(), cfg)
		require.NoError(t, err)
		require.NoError(t, writer.Write(t.Context(), second))

		msg, err := st.GetMsg(t.Context(), 2)
		require.NoError(t, err)
		require.JSONEq(t, string(second[0]), string(msg.Data))
	})

	t.Run("OneLogWithoutStream", func(t *testing.T) {
		_, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
			Name:     "some",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{"some.stored"},
		})
		require.NoError(t, err)

		writer := newWriter(t, ns.ClientURL(), "some.{log.name}")
		stored := json.RawMessage(`{"name":"stored"}`)
		unmatched := json.RawMessage(`{"name":"unmatched"}`)

		require.NoError(t, writer.Write(t.Context(), []json.RawMessage{stored, stored}))
		for _, logs := range [][]json.RawMessage{
			{unmatched, stored, stored},
			{stored, unmatched, stored},
			{stored, stored, unmatched},
		} {
			require.ErrorIs(t, writer.Write(t.Context(), logs), nats.ErrNoResponders)
		}
	})

	t.Run("SeveralAcksPerLog", func(t *testing.T) {
		// Answer like streams in two JetStream domains that both take one subject.
		_, err := nc.Subscribe("domains.*", func(msg *nats.Msg) {
			if msg.Subject == "domains.rejected" {
				_ = msg.Respond([]byte(`{"error":{"code":503,"err_code":10077,"description":"maximum messages exceeded"},"stream":"logs","seq":0}`))
				return
			}
			_ = msg.Respond([]byte(`{"stream":"logs","domain":"leaf","seq":1}`))
			_ = msg.Respond([]byte(`{"stream":"logs","domain":"hub","seq":1}`))
		})
		require.NoError(t, err)
		require.NoError(t, nc.Flush())

		writer := newWriter(t, ns.ClientURL(), "domains.{log.name}")
		stored := json.RawMessage(`{"name":"stored"}`)

		require.NoError(t, writer.Write(t.Context(), []json.RawMessage{stored, stored}))
		err = writer.Write(t.Context(), []json.RawMessage{stored, json.RawMessage(`{"name":"rejected"}`)})
		require.ErrorContains(t, err, "maximum messages exceeded")
	})

	t.Run("DisconnectedBeforeAck", func(t *testing.T) {
		ns := makeNatsServer(t)
		defer ns.Shutdown()

		nc := makeNatsClient(t, ns.ClientURL())
		defer nc.Close()

		// This subscriber receives the log but never acknowledges it.
		sub, err := nc.SubscribeSync("unacked")
		require.NoError(t, err)
		require.NoError(t, nc.Flush())

		writer := newWriter(t, ns.ClientURL(), "unacked")
		writer.timeout = 500 * time.Millisecond
		result := make(chan error, 1)
		go func() {
			result <- writer.Write(t.Context(), []json.RawMessage{json.RawMessage(`{"name":"lost"}`)})
		}()

		_, err = sub.NextMsg(natsTestTimeout)
		require.NoError(t, err)
		ns.Shutdown()

		require.Error(t, <-result)
	})

	t.Run("PendingAcksAreLimited", func(t *testing.T) {
		sub, err := nc.SubscribeSync("pending")
		require.NoError(t, err)
		require.NoError(t, nc.Flush())

		writer := newWriter(t, ns.ClientURL(), "pending")
		logs := make([]json.RawMessage, 2*natsStreamMaxPending+1)
		for i := range logs {
			logs[i] = json.RawMessage(`{"name":"pending"}`)
		}
		result := make(chan error, 1)
		go func() {
			result <- writer.Write(t.Context(), logs)
		}()

		ack := []byte(`{"stream":"logs","seq":1}`)
		for range 2 {
			var pending []*nats.Msg
			for range natsStreamMaxPending {
				msg, err := sub.NextMsg(natsTestTimeout)
				require.NoError(t, err)
				pending = append(pending, msg)
			}

			// No more logs arrive until these are acknowledged.
			_, err = sub.NextMsg(100 * time.Millisecond)
			require.ErrorIs(t, err, nats.ErrTimeout)
			for _, msg := range pending {
				require.NoError(t, msg.Respond(ack))
			}
		}
		last, err := sub.NextMsg(natsTestTimeout)
		require.NoError(t, err)
		require.NoError(t, last.Respond(ack))
		require.NoError(t, <-result)
	})

	t.Run("SubscriptionsDoNotGrow", func(t *testing.T) {
		_, err := js.CreateStream(t.Context(), jetstream.StreamConfig{
			Name:     "many",
			Storage:  jetstream.MemoryStorage,
			Subjects: []string{"many"},
		})
		require.NoError(t, err)

		writer := newWriter(t, ns.ClientURL(), "many")
		before := writer.client.NumSubscriptions()

		for range 10 {
			require.NoError(t, writer.Write(t.Context(), makeNatsLogs(t)))
		}
		require.Equal(t, before, writer.client.NumSubscriptions())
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

		// Writing invalid JSON should result in an error.
		err = writer.Write(t.Context(), invalidLogs)

		require.Error(t, err)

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

		// Writing invalid JSON should result in an error.
		err = writer.Write(ctx, invalidLogs)

		require.Error(t, err)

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
