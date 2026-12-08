package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

var (
	errNotSignedIn     = errors.New("not signed in")
	errAlreadySignedIn = errors.New("already signed in")
	errPaused          = errors.New("syncing is paused")
	errLoginCancelled  = errors.New("sign-in cancelled")
	errLocked          = errors.New("another kumokeep-sync is running")
)

// codes maps errors to control socket codes, both ways: the daemon sends
// codes, the CLI turns them back into these errors to describe them.
var codes = []struct {
	code string
	err  error
}{
	{control.CodeSignedOut, api.ErrSignedOut},
	{control.CodeKeyringLocked, secrets.ErrKeyringUnavailable},
	{control.CodeNotSignedIn, errNotSignedIn},
	{control.CodeAlreadySignedIn, errAlreadySignedIn},
	{control.CodePaused, errPaused},
	{control.CodeLocalMissing, syncengine.ErrLocalMissing},
	{control.CodeRemoteMissing, syncengine.ErrRemoteMissing},
	{control.CodePairOverlap, config.ErrPairOverlap},
	{control.CodePairNotFound, config.ErrPairNotFound},
	{control.CodeBadLocal, config.ErrBadLocal},
	{control.CodeBadRemote, config.ErrBadRemote},
	{control.CodeInvalidServer, config.ErrInvalidServer},
	{control.CodeInsecureServer, config.ErrInsecureServer},
	{control.CodeLoginDenied, login.ErrDenied},
	{control.CodeLoginTimeout, login.ErrTimeout},
	{control.CodeLoginCancelled, errLoginCancelled},
	{control.CodeVaultNotAllowed, errVaultNotAllowed},
	{control.CodeVaultNoAccount, errVaultNoAccount},
	{control.CodeWrongPassword, errWrongPassword},
	{control.CodeVaultFormat, errVaultFormat},
}

// toControl turns an error into a control error.
func toControl(err error) *control.Error {
	var ce *control.Error
	if errors.As(err, &ce) {
		return ce
	}
	for _, c := range codes {
		if errors.Is(err, c.err) {
			e := &control.Error{Code: c.code, Message: err.Error()}
			if c.code == control.CodePairOverlap {
				e.Detail = strings.TrimPrefix(err.Error(), config.ErrPairOverlap.Error()+": ")
			}
			return e
		}
	}
	return &control.Error{Code: control.CodeInternal, Message: err.Error()}
}

// fromControl turns a control error back into the error it stands for.
func fromControl(err error) error {
	var ce *control.Error
	if !errors.As(err, &ce) {
		return err
	}
	for _, c := range codes {
		if ce.Code == c.code {
			if ce.Detail != "" {
				return fmt.Errorf("%w: %s", c.err, ce.Detail)
			}
			return c.err
		}
	}
	return errors.New(ce.Message)
}

// pairError turns a stored pair error (an English message) into a control
// error.
func pairError(msg string) *control.Error {
	if msg == "" {
		return nil
	}
	for _, e := range []error{syncengine.ErrLocalMissing, syncengine.ErrRemoteMissing, api.ErrSignedOut} {
		if msg == e.Error() {
			return toControl(e)
		}
	}
	return &control.Error{Code: control.CodeSyncFailed, Message: msg}
}
