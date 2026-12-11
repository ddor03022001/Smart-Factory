package plc

import (
	"time"
)

// ClockWatchdog generates the PLC 1Hz heartbeat and detects echo timeouts on Clock Send PLC (> 1.5s).
type ClockWatchdog struct {
	halfPeriod time.Duration
	timeout    time.Duration
	strictMode bool

	clockVal       bool
	toggleElapsed  time.Duration
	frozen         bool

	lastEchoVal    bool
	echoInit       bool
	echoStall      time.Duration
	commLost       bool
}

// NewClockWatchdog initializes the 1Hz clock generator and echo watchdog.
func NewClockWatchdog(halfPeriodMS, timeoutMS int, mode string) *ClockWatchdog {
	return &ClockWatchdog{
		halfPeriod: time.Duration(halfPeriodMS) * time.Millisecond,
		timeout:    time.Duration(timeoutMS) * time.Millisecond,
		strictMode: mode == "strict",
		clockVal:   false,
	}
}

// Step advances clock generation and checks Clock Send PLC echo freshness.
// Returns (clock1Hz, commLost, newlyLost, newlyRestored).
func (c *ClockWatchdog) Step(dt time.Duration, echoVal bool) (clock bool, commLost bool, newlyLost bool, newlyRestored bool) {
	if !c.frozen {
		c.toggleElapsed += dt
		for c.toggleElapsed >= c.halfPeriod {
			c.toggleElapsed -= c.halfPeriod
			c.clockVal = !c.clockVal
		}
	}

	if !c.echoInit {
		c.echoInit = true
		c.lastEchoVal = echoVal
		c.echoStall = 0
	} else if echoVal != c.lastEchoVal {
		c.lastEchoVal = echoVal
		c.echoStall = 0
		if c.commLost {
			c.commLost = false
			newlyRestored = true
		}
	} else {
		c.echoStall += dt
		if c.echoStall > c.timeout && !c.commLost {
			c.commLost = true
			newlyLost = true
		}
	}

	return c.clockVal, c.commLost, newlyLost, newlyRestored
}

// SetFrozen pauses or resumes toggling Clock 1Hz (for disconnect scenario testing).
func (c *ClockWatchdog) SetFrozen(freeze bool) {
	c.frozen = freeze
}

// IsFrozen reports whether Clock 1Hz toggling is paused.
func (c *ClockWatchdog) IsFrozen() bool {
	return c.frozen
}

// SetStrictMode switches between "strict" (raises Warning_W1 bit 3) and "monitor" mode.
func (c *ClockWatchdog) SetStrictMode(strict bool) {
	c.strictMode = strict
}

// StrictMode reports whether strict clock watchdog fault generation is active.
func (c *ClockWatchdog) StrictMode() bool {
	return c.strictMode
}

// CommLost reports whether Clock Send PLC has stalled past the timeout threshold.
func (c *ClockWatchdog) CommLost() bool {
	return c.commLost
}

// Reset clears watchdog timers.
func (c *ClockWatchdog) Reset() {
	c.toggleElapsed = 0
	c.echoStall = 0
	c.commLost = false
	c.echoInit = false
}
