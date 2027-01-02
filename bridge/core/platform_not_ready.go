package core

import "errors"

// ErrPlatformNotReady marks a platform call refused because the connection is
// not up yet (startup, reconnect). Background sweeps stop on it instead of
// failing — and logging — once per item until the platform comes back.
var ErrPlatformNotReady = errors.New("platform not ready")

// ErrChannelGone marks a platform call refused because the target channel no
// longer exists (for example, Discord HTTP 404 Unknown Channel / code 10003).
// Callers prune the dead channel from persisted state instead of retrying it.
var ErrChannelGone = errors.New("channel gone")
