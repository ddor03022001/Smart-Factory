package seer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrDisconnected is returned when a SEER TCP channel is closed or unreachable.
	ErrDisconnected = errors.New("seer: robot TCP channel disconnected")
	// ErrBackoffWait is returned when a reconnect attempt is deferred by exponential backoff.
	ErrBackoffWait = errors.New("seer: reconnect waiting on backoff")
)

// Transport is the narrow interface between seer.Adapter and the SEER robot TCP link.
type Transport interface {
	Connect(ctx context.Context) error
	Close() error
	IsConnected() bool
	OnOnlineChange(fn func(online bool))
	StatusAll1(ctx context.Context) (StatusAll1, error)
	EmergencyStatus(ctx context.Context) (EmergencyResp, error)
	TaskStatus(ctx context.Context) (TaskStatusResp, error)
	PureFixedPath(ctx context.Context, sourceID, targetStationID string) error
	PauseNavigation(ctx context.Context) error
	ResumeNavigation(ctx context.Context) error
	CancelNavigation(ctx context.Context) error
	StopRobot(ctx context.Context) error
	SoftEmergency(ctx context.Context, active bool) error
	PreemptControl(ctx context.Context, nickName string) error
}

// ClientConfig configures the 5 TCP channels of one SEER/RBK robot.
// All ports must be supplied explicitly by configuration (no hard-coded ports).
type ClientConfig struct {
	Host            string
	StatusPort      int
	ControlPort     int
	NavigationPort  int
	ConfigPort      int
	OtherPort       int
	DialTimeout     time.Duration
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	BackoffMin      time.Duration
	BackoffMax      time.Duration
	MaxBodyBytes        uint32
	DisablePriorityConn bool // false (default): dedicated socket on NavigationPort for 3001/3003; true (SEER_PRIORITY_CONN=false): single socket
	PreemptControl      bool // opt-in: default false (never silently preempts control)
	PreemptNickName     string
}

// Validate verifies required host and non-zero ports and applies safe timing defaults.
func (c *ClientConfig) Validate() error {
	if c.Host == "" {
		return errors.New("seer: host is required")
	}
	for name, port := range map[string]int{
		"statusPort":     c.StatusPort,
		"controlPort":    c.ControlPort,
		"navigationPort": c.NavigationPort,
		"configPort":     c.ConfigPort,
		"otherPort":      c.OtherPort,
	} {
		if port <= 0 || port > 65535 {
			return fmt.Errorf("seer: %s must be in 1..65535, got %d", name, port)
		}
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = 2 * time.Second
	}
	if c.ReadTimeout <= 0 {
		c.ReadTimeout = 2 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 2 * time.Second
	}
	if c.BackoffMin <= 0 {
		c.BackoffMin = 200 * time.Millisecond
	}
	if c.BackoffMax < c.BackoffMin {
		c.BackoffMax = max(c.BackoffMin*16, 5*time.Second)
	}
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if c.PreemptNickName == "" {
		c.PreemptNickName = "smartfactory-adapter-seer"
	}
	return nil
}

type channelConn struct {
	role    Channel
	addr    string
	maxBody uint32

	// ioMu serializes I/O on THIS channel only, so Status polling never blocks
	// priority Control (2000), Navigation (3001/3003), or Other (6004) channels.
	ioMu   sync.Mutex
	conn   net.Conn
	reader *FrameReader
	seq    uint16

	stateMu    sync.Mutex
	connected  bool
	closed     bool
	dialGen    uint64
	backoff    time.Duration
	nextDialAt time.Time
}

func (ch *channelConn) isConnected() bool {
	ch.stateMu.Lock()
	defer ch.stateMu.Unlock()
	return ch.connected && !ch.closed
}

func (ch *channelConn) nextSeq() uint16 {
	ch.seq++
	if ch.seq == 0 {
		ch.seq = 1
	}
	return ch.seq
}

// Client manages 5 independent TCP connections to a single SEER/RBK AMR.
type Client struct {
	cfg           ClientConfig
	channels      map[Channel]*channelConn
	now           func() time.Time
	statusDropGen atomic.Uint64

	cbMu       sync.Mutex
	onOnline   func(bool)
	lastKnown  bool
	lastOnline bool
}

var _ Transport = (*Client)(nil)

// NewClient validates cfg and prepares the 5 independent SEER TCP channels.
func NewClient(cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	mk := func(role Channel, port int) *channelConn {
		return &channelConn{
			role:    role,
			addr:    net.JoinHostPort(cfg.Host, strconv.Itoa(port)),
			maxBody: cfg.MaxBodyBytes,
			backoff: cfg.BackoffMin,
		}
	}
	channels := map[Channel]*channelConn{
		ChanStatus:     mk(ChanStatus, cfg.StatusPort),
		ChanControl:    mk(ChanControl, cfg.ControlPort),
		ChanNavigation: mk(ChanNavigation, cfg.NavigationPort),
		ChanConfig:     mk(ChanConfig, cfg.ConfigPort),
		ChanOther:      mk(ChanOther, cfg.OtherPort),
	}
	if !cfg.DisablePriorityConn {
		channels[ChanNavigationPriority] = mk(ChanNavigationPriority, cfg.NavigationPort)
	}
	return &Client{
		cfg:      cfg,
		channels: channels,
		now:      time.Now,
	}, nil
}

// OnOnlineChange registers a callback fired on online/offline transitions.
func (c *Client) OnOnlineChange(fn func(online bool)) {
	c.cbMu.Lock()
	c.onOnline = fn
	c.cbMu.Unlock()
}

// IsConnected reports whether the authoritative status channel is connected.
func (c *Client) IsConnected() bool {
	return c.channels[ChanStatus].isConnected()
}

// Connect dials all required channels for this robot. If PreemptControl is explicitly
// enabled in config, it also requests control lock (4005) on the Config channel.
func (c *Client) Connect(ctx context.Context) error {
	order := []Channel{ChanStatus, ChanControl, ChanNavigation}
	if !c.cfg.DisablePriorityConn {
		order = append(order, ChanNavigationPriority)
	}
	order = append(order, ChanOther)
	if c.cfg.PreemptControl {
		order = append(order, ChanConfig)
	}
	var firstErr error
	for _, role := range order {
		ch := c.channels[role]
		ch.ioMu.Lock()
		err := c.ensureConnectedLocked(ctx, ch, true)
		ch.ioMu.Unlock()
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil && c.cfg.PreemptControl {
		if err := c.PreemptControl(ctx, c.cfg.PreemptNickName); err != nil {
			return fmt.Errorf("seer: preempt control: %w", err)
		}
	}
	c.notifyOnline()
	return firstErr
}

// Close closes all 5 channels and stops any further reconnection.
func (c *Client) Close() error {
	for _, ch := range c.channels {
		ch.stateMu.Lock()
		ch.closed = true
		ch.connected = false
		ch.stateMu.Unlock()

		ch.ioMu.Lock()
		if ch.conn != nil {
			_ = ch.conn.Close()
			ch.conn = nil
			ch.reader = nil
		}
		ch.ioMu.Unlock()
	}
	c.notifyOnline()
	return nil
}

// StatusAll1 polls ReqRobotStatusAll1 (1100) on the Status channel.
func (c *Client) StatusAll1(ctx context.Context) (StatusAll1, error) {
	body, err := c.call(ctx, ChanStatus, ReqRobotStatusAll1, StatusAll1Req{ReturnLaser: false}, false)
	if err != nil {
		return StatusAll1{}, err
	}
	var st StatusAll1
	if err := json.Unmarshal(body, &st); err != nil {
		return StatusAll1{}, fmt.Errorf("seer: decode status_all1: %w", err)
	}
	if st.RetCode != 0 {
		return StatusAll1{}, &RobotError{ReqID: ReqRobotStatusAll1, RetCode: st.RetCode, ErrMsg: st.ErrMsg}
	}
	return st, nil
}

// EmergencyStatus queries ReqEmergency (1012) on the Status channel to check hardware and software E-Stop flags.
func (c *Client) EmergencyStatus(ctx context.Context) (EmergencyResp, error) {
	body, err := c.call(ctx, ChanStatus, ReqEmergency, nil, true)
	if err != nil {
		return EmergencyResp{}, err
	}
	var em EmergencyResp
	if err := json.Unmarshal(body, &em); err != nil {
		return EmergencyResp{}, fmt.Errorf("seer: decode emergency_status: %w", err)
	}
	if em.RetCode != 0 {
		return EmergencyResp{}, &RobotError{ReqID: ReqEmergency, RetCode: em.RetCode, ErrMsg: em.ErrMsg}
	}
	return em, nil
}

// TaskStatus queries ReqTaskStatus (1110) on the Status channel to inspect active navigation legs.
func (c *Client) TaskStatus(ctx context.Context) (TaskStatusResp, error) {
	body, err := c.call(ctx, ChanStatus, ReqTaskStatus, nil, true)
	if err != nil {
		return TaskStatusResp{}, err
	}
	var ts TaskStatusResp
	if err := json.Unmarshal(body, &ts); err != nil {
		return TaskStatusResp{}, fmt.Errorf("seer: decode task_status: %w", err)
	}
	if ts.RetCode != 0 {
		return TaskStatusResp{}, &RobotError{ReqID: ReqTaskStatus, RetCode: ts.RetCode, ErrMsg: ts.ErrMsg}
	}
	return ts, nil
}

// PureFixedPath sends ReqPureFixedPath (3051) on the normal Navigation channel.
func (c *Client) PureFixedPath(ctx context.Context, sourceID, targetStationID string) error {
	if sourceID == "" {
		sourceID = "SELF_POSITION"
	}
	body, err := c.call(ctx, ChanNavigation, ReqPureFixedPath, PureFixedPathReq{SourceID: sourceID, ID: targetStationID}, false)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqPureFixedPath, body)
}

func (c *Client) navPriorityChannel() Channel {
	if c.cfg.DisablePriorityConn {
		return ChanNavigation
	}
	return ChanNavigationPriority
}

// PauseNavigation sends ReqPauseNavigation (3001) on the dedicated priority Navigation
// connection when enabled (default), or falls back to the single Navigation connection
// when DisablePriorityConn (SEER_PRIORITY_CONN=false) is set.
func (c *Client) PauseNavigation(ctx context.Context) error {
	body, err := c.call(ctx, c.navPriorityChannel(), ReqPauseNavigation, nil, true)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqPauseNavigation, body)
}

// ResumeNavigation sends ReqResumeNavigate (3002) on the normal Navigation channel.
func (c *Client) ResumeNavigation(ctx context.Context) error {
	body, err := c.call(ctx, ChanNavigation, ReqResumeNavigate, nil, false)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqResumeNavigate, body)
}

// CancelNavigation sends ReqCancelNavigate (3003) on the dedicated priority Navigation
// connection when enabled (default), or falls back to the single Navigation connection
// when DisablePriorityConn (SEER_PRIORITY_CONN=false) is set.
func (c *Client) CancelNavigation(ctx context.Context) error {
	body, err := c.call(ctx, c.navPriorityChannel(), ReqCancelNavigate, nil, true)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqCancelNavigate, body)
}

// StopRobot sends ReqStopRobot (2000) on the Control channel (priority).
func (c *Client) StopRobot(ctx context.Context) error {
	body, err := c.call(ctx, ChanControl, ReqStopRobot, nil, true)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqStopRobot, body)
}

// SoftEmergency sends ReqSoftEmergency (6004) on the Other channel (priority).
// NOTE: Software E-Stop only; NOT a safety-rated (SIL/PLe) hardware emergency stop.
func (c *Client) SoftEmergency(ctx context.Context, active bool) error {
	body, err := c.call(ctx, ChanOther, ReqSoftEmergency, SoftEmergencyReq{Status: active}, true)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqSoftEmergency, body)
}

// PreemptControl sends optional ReqPreemptControl (4005) on the Config channel.
func (c *Client) PreemptControl(ctx context.Context, nickName string) error {
	if nickName == "" {
		nickName = c.cfg.PreemptNickName
	}
	body, err := c.call(ctx, ChanConfig, ReqPreemptControl, PreemptControlReq{NickName: nickName}, true)
	if err != nil {
		return err
	}
	return checkBaseResp(ReqPreemptControl, body)
}

func (c *Client) call(ctx context.Context, role Channel, reqID uint16, payload any, bypassBackoff bool) ([]byte, error) {
	ch := c.channels[role]
	ch.ioMu.Lock()
	defer ch.ioMu.Unlock()

	if err := c.ensureConnectedLocked(ctx, ch, bypassBackoff); err != nil {
		return nil, err
	}

	var reqBody []byte
	if payload != nil {
		var err error
		reqBody, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("seer: marshal req %d: %w", reqID, err)
		}
	}

	seq := ch.nextSeq()
	wDeadline := effectiveDeadline(ctx, c.now().Add(c.cfg.WriteTimeout))
	if err := ch.conn.SetWriteDeadline(wDeadline); err != nil {
		c.dropChannelLocked(ch)
		return nil, fmt.Errorf("seer: set write deadline (%s): %w", role, err)
	}
	if err := WriteFrame(ch.conn, reqID, seq, reqBody); err != nil {
		c.dropChannelLocked(ch)
		return nil, fmt.Errorf("seer: write req %d (%s): %w", reqID, role, err)
	}

	rDeadline := effectiveDeadline(ctx, c.now().Add(c.cfg.ReadTimeout))
	if err := ch.conn.SetReadDeadline(rDeadline); err != nil {
		c.dropChannelLocked(ch)
		return nil, fmt.Errorf("seer: set read deadline (%s): %w", role, err)
	}

	wantResID := ResponseID(reqID)
	for {
		frame, err := ch.reader.ReadFrame()
		if err != nil {
			c.dropChannelLocked(ch)
			return nil, fmt.Errorf("seer: read resp %d (%s): %w", reqID, role, err)
		}
		if frame.Seq != seq {
			// Discard stale/unsolicited response frames until the matching seq arrives.
			continue
		}
		if frame.MsgType != wantResID {
			c.dropChannelLocked(ch)
			return nil, fmt.Errorf("%w: req %d got msgType=%d want %d", ErrUnexpectedType, reqID, frame.MsgType, wantResID)
		}
		return frame.Body, nil
	}
}

func (c *Client) ensureConnectedLocked(ctx context.Context, ch *channelConn, bypassBackoff bool) error {
	curGen := c.statusDropGen.Load()
	ch.stateMu.Lock()
	if ch.closed {
		ch.stateMu.Unlock()
		return ErrDisconnected
	}
	// If the authoritative Status channel dropped since this auxiliary channel was dialed,
	// proactively discard the potentially half-closed idle socket and re-dial fresh before writing.
	if ch.connected && ch.conn != nil && ch.role != ChanStatus && ch.dialGen != curGen {
		oldConn := ch.conn
		ch.conn = nil
		ch.reader = nil
		ch.connected = false
		ch.backoff = c.cfg.BackoffMin
		ch.nextDialAt = time.Time{}
		ch.stateMu.Unlock()
		_ = oldConn.Close()
		ch.stateMu.Lock()
		if ch.closed {
			ch.stateMu.Unlock()
			return ErrDisconnected
		}
	}
	if ch.connected && ch.conn != nil {
		ch.stateMu.Unlock()
		return nil
	}
	now := c.now()
	if !bypassBackoff && !ch.nextDialAt.IsZero() && now.Before(ch.nextDialAt) {
		ch.stateMu.Unlock()
		return fmt.Errorf("%w (%s until %s)", ErrBackoffWait, ch.role, ch.nextDialAt.Format(time.RFC3339Nano))
	}
	ch.stateMu.Unlock()

	dialer := net.Dialer{Timeout: c.cfg.DialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", ch.addr)
	if err != nil {
		ch.stateMu.Lock()
		wait := ch.backoff
		ch.nextDialAt = c.now().Add(wait)
		next := wait * 2
		if next > c.cfg.BackoffMax {
			next = c.cfg.BackoffMax
		}
		ch.backoff = next
		ch.connected = false
		ch.stateMu.Unlock()
		c.notifyOnline()
		return fmt.Errorf("%w (%s %s): %v", ErrDisconnected, ch.role, ch.addr, err)
	}

	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(15 * time.Second)
	}

	ch.conn = conn
	ch.reader = NewFrameReader(conn, ch.maxBody)
	ch.stateMu.Lock()
	if ch.closed {
		ch.stateMu.Unlock()
		_ = conn.Close()
		ch.conn = nil
		ch.reader = nil
		return ErrDisconnected
	}
	ch.connected = true
	ch.dialGen = c.statusDropGen.Load()
	ch.backoff = c.cfg.BackoffMin
	ch.nextDialAt = time.Time{}
	ch.stateMu.Unlock()

	c.notifyOnline()
	return nil
}

func (c *Client) dropChannelLocked(ch *channelConn) {
	if ch.role == ChanStatus {
		c.statusDropGen.Add(1)
	}
	if ch.conn != nil {
		_ = ch.conn.Close()
		ch.conn = nil
		ch.reader = nil
	}
	ch.stateMu.Lock()
	ch.connected = false
	ch.nextDialAt = c.now().Add(ch.backoff)
	next := ch.backoff * 2
	if next > c.cfg.BackoffMax {
		next = c.cfg.BackoffMax
	}
	ch.backoff = next
	ch.stateMu.Unlock()
	c.notifyOnline()
}

func (c *Client) notifyOnline() {
	online := c.IsConnected()
	c.cbMu.Lock()
	cb := c.onOnline
	if c.lastKnown && c.lastOnline == online {
		c.cbMu.Unlock()
		return
	}
	c.lastKnown = true
	c.lastOnline = online
	c.cbMu.Unlock()
	if cb != nil {
		cb(online)
	}
}

func effectiveDeadline(ctx context.Context, fallback time.Time) time.Time {
	if dl, ok := ctx.Deadline(); ok && dl.Before(fallback) {
		return dl
	}
	return fallback
}
