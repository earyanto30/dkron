package dkron

import (
	"bytes"
	"sync"
	"time"

	"github.com/armon/circbuf"
	typesv1 "github.com/distribworks/dkron/v4/gen/proto/types/v1"
	"google.golang.org/protobuf/proto"
)

const (
	liveOutputInterval = time.Second
	// maxPendingOutput limits the memory used between two updates.
	maxPendingOutput = 64 * 1024
)

// liveOutput collects the output of a running execution, and sends all of it to the server
// at most once per interval. Executors call Update with each new part.
type liveOutput struct {
	mu        sync.Mutex
	execution *typesv1.Execution
	send      func(*typesv1.Execution) error
	secrets   []string
	// pending is not masked yet
	pending []byte
	output  *circbuf.Buffer
	timer   *time.Timer
	stopped bool
}

func newLiveOutput(execution *typesv1.Execution, secrets []string, send func(*typesv1.Execution) error) *liveOutput {
	output, _ := circbuf.NewBuffer(maxBufSize)
	return &liveOutput{
		execution: proto.Clone(execution).(*typesv1.Execution),
		send:      send,
		secrets:   secretValues(secrets),
		output:    output,
	}
}

// Update implements plugin.StatusHelper.
func (l *liveOutput) Update(b []byte, _ bool) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return 0, nil
	}
	l.pending = append(l.pending, b...)
	if len(l.pending) >= maxPendingOutput {
		l.collect()
	}
	if l.timer == nil {
		l.timer = time.AfterFunc(liveOutputInterval, l.flush)
	}
	return 0, nil
}

// collect masks the pending output, except the end if it can be the beginning of a secret.
func (l *liveOutput) collect() {
	end := safeLength(l.pending, l.secrets)
	_, _ = l.output.Write(maskValues(l.pending[:end], l.secrets))
	l.pending = append([]byte(nil), l.pending[end:]...)
}

func (l *liveOutput) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timer = nil
	if l.stopped {
		return
	}
	l.collect()
	l.execution.Output = bytes.Clone(l.output.Bytes())
	if err := l.send(l.execution); err != nil {
		// The server is gone, sending the result will fail too and has a fallback
		l.stopped = true
	}
}

// stop returns when nothing else will be sent, so the result can be.
func (l *liveOutput) stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopped = true
	if l.timer != nil {
		l.timer.Stop()
	}
}

// safeLength returns how much of the output can be masked without knowing what follows: up to
// the first value that crosses that point, or that may be starting there.
func safeLength(output []byte, values []string) int {
	end := len(output)
	for moved := true; moved; {
		moved = false
		for _, value := range values {
			for i := max(0, end-len(value)+1); i < end; i++ {
				rest := output[i:]
				if bytes.HasPrefix(rest, []byte(value)) || len(rest) < len(value) && value[:len(rest)] == string(rest) {
					end, moved = i, true
					break
				}
			}
		}
	}
	return end
}
