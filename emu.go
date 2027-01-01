package emu

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"oddparts.dev/unifi-emu/inform"
)

// Option customizes an Emu fleet.
type Option func(*Emu)

// WithInformInterval sets the inform interval every added device starts with.
// Controller responses can still retune it per device later.
func WithInformInterval(d time.Duration) Option {
	return func(e *Emu) { e.interval = d }
}

// WithStateDir keeps each device's adoption state in dir, so a restarted
// fleet comes back adopted instead of pending. Add resumes a device from its
// file when there is one, and the device rewrites the file whenever the
// controller changes its state. A file that exists wins over
// DeviceSpec.Resume, because it is the newer of the two. The file is
// inform.SessionState as JSON, named for the MAC: 0227221e0011.json for
// 02:27:22:1e:00:11.
func WithStateDir(dir string) Option {
	return func(e *Emu) {
		if dir == "" {
			e.stateStore = nil
			return
		}
		e.stateStore = &fileStateStore{dir: dir}
	}
}

// WithStateStore sets the backend used to load and persist per-device adoption state.
func WithStateStore(store StateStore) Option {
	return func(e *Emu) { e.stateStore = store }
}

// WithCaptureWriter records every decoded inform and controller reply as
// NDJSON to w. A nil writer leaves capture governed by SIM_CAPTURE.
func WithCaptureWriter(w io.Writer) Option {
	return func(e *Emu) {
		if w == nil {
			e.capture = nil
			return
		}
		e.capture = &captureSink{w: w}
	}
}

// Emu is a fleet of emulated UniFi devices informing one controller.
type Emu struct {
	informURL  string
	interval   time.Duration
	stateStore StateStore
	capture    *captureSink

	mu      sync.Mutex
	devices map[string]*device // keyed by normalized MAC
	notify  chan struct{}      // closed and replaced on every device state change
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New builds a fleet whose devices will inform informURL. informURL is kept
// verbatim and reported to the controller as each device's inform_url. A
// controller rejects an inform whose host is not an IP ("invalid inform_ip
// <host>") once adoption starts, so a caller passing a hostname should resolve
// it to an IP first with ResolveInformURL; IP literals need no such step.
func New(informURL string, opts ...Option) *Emu {
	e := &Emu{
		informURL: informURL,
		interval:  10 * time.Second,
		devices:   map[string]*device{},
		notify:    make(chan struct{}),
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// normalizeMAC returns the canonical lowercase colon form of s, so fleet
// lookups match however the caller spelled the address.
func normalizeMAC(s string) (string, error) {
	hw, err := net.ParseMAC(s)
	if err != nil {
		return "", fmt.Errorf("bad MAC %q: %w", s, err)
	}
	if len(hw) != 6 {
		return "", fmt.Errorf("bad MAC %q: want a 6-byte address, got %d bytes", s, len(hw))
	}
	return hw.String(), nil
}

// Add validates specs and adds them to the fleet. MACs are normalized before
// keying, so the same device added twice errors however it was spelled. The
// first invalid spec aborts the call; earlier specs stay added. Add errors
// once Start has been called: a running fleet is fixed, and devices added
// after Start would never be launched.
func (e *Emu) Add(specs ...DeviceSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return fmt.Errorf("emu: cannot Add after Start")
	}
	for _, spec := range specs {
		mac, err := normalizeMAC(spec.MAC)
		if err != nil {
			return err
		}
		if _, dup := e.devices[mac]; dup {
			return fmt.Errorf("emu: duplicate MAC %q", mac)
		}
		spec.MAC = mac
		if e.stateStore != nil {
			saved, err := e.stateStore.Load(mac)
			if err != nil {
				return err
			}
			if saved != nil {
				spec.Resume = saved
			}
		}
		d, err := newDevice(spec, e.informURL)
		if err != nil {
			return err
		}
		d.interval = e.interval
		d.onState = e.notifyState
		if e.capture != nil {
			d.capture = e.capture
		}
		if err := e.keepState(d, spec.Resume != nil); err != nil {
			return err
		}
		e.devices[mac] = d
	}
	return nil
}

// keepState wires d to save its state into the configured store. A resumed
// device is saved at once, so the store holds every device with something to
// resume even when the controller changes nothing this run.
func (e *Emu) keepState(d *device, resumed bool) error {
	if e.stateStore == nil {
		return nil
	}
	mac := d.spec.MAC
	store := e.stateStore
	d.save = func(st inform.SessionState) error { return store.Save(mac, st) }
	if resumed {
		if err := d.save(d.session.State()); err != nil {
			return fmt.Errorf("save state for %s: %w", mac, err)
		}
	}
	return nil
}

func (e *Emu) notifyState() {
	e.mu.Lock()
	close(e.notify)
	e.notify = make(chan struct{})
	e.mu.Unlock()
}

// Start launches one inform goroutine per device, all tied to ctx. Start is
// one-shot: a second Start errors "emu: already started" even after Stop — that is
// intended, build a fresh fleet with New to restart. Starting an empty fleet
// errors rather than welding it shut: once started, Add rejects new devices.
func (e *Emu) Start(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started {
		return fmt.Errorf("emu: already started")
	}
	if len(e.devices) == 0 {
		return fmt.Errorf("emu: no devices added")
	}
	if e.interval <= 0 {
		return fmt.Errorf("emu: inform interval must be positive, got %s", e.interval)
	}
	e.started = true
	ctx, e.cancel = context.WithCancel(ctx)
	for _, d := range e.devices {
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			d.run(ctx)
		}()
	}
	return nil
}

// State reports the adoption state of one device, ok=false when mac is
// unknown to the fleet or unparseable.
func (e *Emu) State(mac string) (DeviceState, bool) {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return 0, false
	}
	e.mu.Lock()
	d, ok := e.devices[norm]
	e.mu.Unlock()
	if !ok {
		return 0, false
	}
	return d.State(), true
}

// WaitState blocks until mac reaches want or ctx is done. The timeout error
// names the last observed state so a stalled adoption tells the caller where
// it stalled.
func (e *Emu) WaitState(ctx context.Context, mac string, want DeviceState) error {
	norm, err := normalizeMAC(mac)
	if err != nil {
		return fmt.Errorf("unknown device %q", mac)
	}
	for {
		// Read notify before sampling state so any transition missed by State() closes ch.
		e.mu.Lock()
		d, ok := e.devices[norm]
		ch := e.notify
		e.mu.Unlock()
		if !ok {
			return fmt.Errorf("unknown device %q", mac)
		}
		got := d.State()
		if got == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s to reach %s: %w (last state %s)",
				mac, want, ctx.Err(), got)
		case <-ch:
		}
	}
}

// Stop cancels every device loop and waits for them to return. It is safe to
// call more than once.
func (e *Emu) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	e.wg.Wait()
}
