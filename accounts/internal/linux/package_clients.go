package linux

import (
	"errors"
	"time"
)

// NodeSource's release line, pinned repository key and state paths.
const (
	NodeLine           = 26
	NodeKeyURL         = "https://rpm.nodesource.com/gpgkey/ns-operations-public.key"
	NodeKeyFingerprint = "242B813831AF09562B6C46F76B88DA4E3AF28A14"
	NodeKeyFile        = "/var/lib/accountsd/nodesource.asc"
	NodeStamp          = "/var/lib/accountsd/nodejs-upgraded"
)

// Chrome's pinned repository key, state paths and stable executable path.
const (
	ChromeKeyURL         = "https://dl.google.com/linux/linux_signing_key.pub"
	ChromeKeyFingerprint = "EB4C1BFD4F042F6DDDCCEC917721F63BD38B4796"
	ChromeKeyFile        = "/var/lib/accountsd/google-chrome.asc"
	ChromeStamp          = "/var/lib/accountsd/google-chrome-upgraded"
	ChromiumPath         = "/usr/local/bin/chromium"
	ChromeBinary         = "/usr/bin/google-chrome"
)

// PackageUpgradeInterval paces upgrades. PackageRetry paces failed attempts.
const (
	PackageUpgradeInterval = 24 * time.Hour
	PackageRetry           = time.Hour
)

// DiagNode and DiagBrowser introduce a failure of their respective package part.
const (
	DiagNode    = "cannot install or update Node"
	DiagBrowser = "cannot install or update the headless browser"
)

// ErrNodeKey and ErrBrowserKey identify a download without the pinned key.
var (
	ErrNodeKey    = errors.New("the NodeSource signing key is not the pinned key")
	ErrBrowserKey = errors.New("the Google signing key is not the pinned key")
)
