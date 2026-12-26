package queue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/tahakcbg/redelivery/internal/sqlite"
)

const GateSuffix = "-gate"

// A gate lets writers of one queue wait in the kernel, which wakes the next one
// at once. SQLite would retry after sleeping for 1 ms or more, longer than most
// writes take. SQLite still takes its own lock, so the gate only affects speed.
//
// The kernel lock belongs to the open file, so any goroutine of this process
// could release it for another. Only the holder of turn may touch it, and an
// abandoned wait keeps its turn until the kernel has answered.
type gate struct {
	file    *os.File
	handle  syscall.RawConn
	timeout time.Duration
	turn    chan struct{}
}

func openGate(path string, timeout time.Duration) (*gate, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open write gate: %w", err)
	}
	handle, err := file.SyscallConn()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open write gate: %w", err), file.Close())
	}
	return &gate{file: file, handle: handle, timeout: timeout, turn: make(chan struct{}, 1)}, nil
}

func (g *gate) enter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	expired := time.NewTimer(g.timeout)
	defer expired.Stop()
	if err := g.takeTurn(ctx, expired.C); err != nil {
		return err
	}
	err := g.lock(syscall.LOCK_NB)
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return g.settle(err)
	}
	entered := make(chan error, 1)
	go func() { entered <- g.lock(0) }()
	select {
	case err := <-entered:
		return g.settle(err)
	case <-expired.C:
		err = sqlite.ErrBusy
	case <-ctx.Done():
		err = ctx.Err()
	}
	go func() {
		if g.settle(<-entered) == nil {
			g.leave()
		}
	}()
	return err
}

// takeTurn tries once before it waits, so a timeout that has already passed
// refuses only a turn that is taken.
func (g *gate) takeTurn(ctx context.Context, expired <-chan time.Time) error {
	select {
	case g.turn <- struct{}{}:
		return nil
	default:
	}
	select {
	case g.turn <- struct{}{}:
		return nil
	case <-expired:
		return sqlite.ErrBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gate) settle(err error) error {
	if err != nil {
		<-g.turn
	}
	return err
}

// lock goes through the raw connection because a wait can be abandoned and
// outlive close. The descriptor then stays valid until the wait returns.
func (g *gate) lock(mode int) error {
	var locked error
	err := g.handle.Control(func(fd uintptr) {
		for {
			locked = syscall.Flock(int(fd), syscall.LOCK_EX|mode)
			if !errors.Is(locked, syscall.EINTR) {
				return
			}
		}
	})
	return errors.Join(err, locked)
}

// leave has no error to report: unlocking fails only for a closed file, and
// closing it has already released the lock.
func (g *gate) leave() {
	_ = g.handle.Control(func(fd uintptr) { _ = syscall.Flock(int(fd), syscall.LOCK_UN) })
	<-g.turn
}

func (g *gate) close() error {
	return g.file.Close()
}
