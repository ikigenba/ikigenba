package google

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
)

// apart reports whether an operation's request needs a connection of its own:
// a second attempt over a dead one would again have no answer.
func apart(operation string) bool { return operation == opSend || operation == opToken }

// fresh returns a transport like base that shares none of its connections and
// keeps none. Request.Close alone keeps a connection from the requests after
// it, but still takes one that an earlier request left in the pool. A transport
// of another kind is returned as it is.
func fresh(base http.RoundTripper) http.RoundTripper {
	shared, ok := base.(*http.Transport)
	if !ok {
		return base
	}
	own := shared.Clone()
	own.DisableKeepAlives = true
	// A clone offers HTTP/2 where the original took it up by itself, but cannot
	// speak it unless told to.
	if shared.TLSNextProto["h2"] != nil {
		own.ForceAttemptHTTP2 = true
	}
	return own
}

// attempt is what a transport tells of the connections of one request. Its
// hooks may be called at any time, also once the request is over.
type attempt struct {
	mu         sync.Mutex
	connecting bool // a connection was asked for and none was got since
}

func (a *attempt) set(connecting bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.connecting = connecting
}

func (a *attempt) trace() *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		GetConn: func(string) { a.set(true) },
		GotConn: func(httptrace.GotConnInfo) { a.set(false) },
	}
}

// neverLeft reports whether a request that failed with err is known not to have
// been sent.
func (a *attempt) neverLeft(err error) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.connecting || undialled(err)
}

// undialled reports whether err holds the failure to make a connection.
func undialled(err error) bool {
	var lookup *net.DNSError
	if errors.As(err, &lookup) {
		return true
	}
	// A proxy's failure is an OpError around the dial's.
	var op *net.OpError
	for errors.As(err, &op) {
		if op.Op == "dial" {
			return true
		}
		err = op.Err
	}
	return false
}
