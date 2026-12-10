package hostworker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The files a host keeps in its data folder, each readable by its owner only (0600).
const (
	KeyFile   = "host.key" // 32 raw bytes
	TokenFile = "token"    // the token and "\n"
	WGKeyFile = "wg.key"   // `wg genkey`'s output and "\n"
)

const (
	joinWait = 60 * time.Second
	wgWait   = 30 * time.Second
	envToken = "FORGE_HOST_TOKEN"
)

// JoinOptions are what a join needs.
type JoinOptions struct {
	API      *API   // Server, Version, HTTP (Token is not sent)
	Code     string // the admin's one-time join code, fjn_...
	Data     string // the data folder; the keys and the token go here
	Endpoint string // where peers reach this host; "": none (null in the request)
	Exec     Exec   // runs wg; nil: WireGuardExec(30 * time.Second)
}

// Join trades a one-time join code for this host's token, in Python's order: the code must start "fjn_";
// DATA/token must not exist; the host key is made once; wg.key is made once with `wg genkey`, then
// `wg pubkey` gives its public half; the request is validated (a bad endpoint fails here with the wire's
// text); POST /api/host/join (no Authorization); a status other than 200 writes no token; the answer's token
// goes to DATA/token.
func Join(ctx context.Context, o JoinOptions) (host.JoinAnswer, error) {
	if !strings.HasPrefix(o.Code, host.JoinPrefix+"_") {
		return host.JoinAnswer{}, errors.New("a join code starts with fjn_; an admin makes one in Forge Web")
	}
	tokenPath := filepath.Join(o.Data, TokenFile)
	if _, err := os.Stat(tokenPath); err == nil {
		return host.JoinAnswer{}, fmt.Errorf("%s exists: this host has joined (remove it to join again)", tokenPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return host.JoinAnswer{}, err
	}
	request, err := joinRequest(ctx, o)
	if err != nil {
		return host.JoinAnswer{}, err
	}
	answer, err := sendJoin(ctx, o.API, request)
	if err != nil {
		return host.JoinAnswer{}, err
	}
	if err := writePrivate(tokenPath, []byte(answer.Token+"\n")); err != nil {
		return host.JoinAnswer{}, err
	}
	return answer, nil
}

// joinRequest makes both keys (once) and the request that carries their public halves.
func joinRequest(ctx context.Context, o JoinOptions) (host.JoinRequest, error) {
	key, err := EnsureKey(o.Data)
	if err != nil {
		return host.JoinRequest{}, err
	}
	run := o.Exec
	if run == nil {
		run = WireGuardExec(wgWait)
	}
	wgPublic, err := wireGuardKey(ctx, o.Data, run)
	if err != nil {
		return host.JoinRequest{}, err
	}
	public, err := fwcrypto.PublicKey(key)
	if err != nil {
		return host.JoinRequest{}, err
	}
	request := host.JoinRequest{Code: o.Code, PublicKey: base64.StdEncoding.EncodeToString(public[:]), WGPublicKey: wgPublic}
	if o.Endpoint != "" {
		request.Endpoint = &o.Endpoint
	}
	if err := request.Validate(); err != nil {
		return host.JoinRequest{}, err
	}
	return request, nil
}

// sendJoin posts the request without a token and reads the answer.
func sendJoin(ctx context.Context, api *API, request host.JoinRequest) (host.JoinAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, joinWait)
	defer cancel()
	data, err := json.Marshal(request)
	if err != nil {
		return host.JoinAnswer{}, err
	}
	// A new API without the token: a join is answered before the host has one, and must not send another.
	anon := &API{Server: api.Server, Version: api.Version, HTTP: api.client()}
	req, err := anon.request(ctx, http.MethodPost, "/api/host/join", bytes.NewReader(data), "application/json")
	if err != nil {
		return host.JoinAnswer{}, err
	}
	resp, err := anon.send(req)
	if err != nil {
		return host.JoinAnswer{}, fmt.Errorf("Forge Web did not answer: %w", err)
	}
	defer drain(resp)
	if resp.StatusCode != http.StatusOK {
		return host.JoinAnswer{}, fmt.Errorf("Forge Web refused (%d): %s", resp.StatusCode, detail(resp))
	}
	var answer host.JoinAnswer
	if err := readJSON(resp, &answer); err != nil {
		return host.JoinAnswer{}, err
	}
	if err := answer.Validate(); err != nil {
		return host.JoinAnswer{}, fmt.Errorf("Forge Web's answer is not valid: %w", err)
	}
	return answer, nil
}

// wireGuardKey is the host's WireGuard public key; the private key is made once (`wg genkey`, 0600).
func wireGuardKey(ctx context.Context, data string, run Exec) (string, error) {
	path := filepath.Join(data, WGKeyFile)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		made, err := run(ctx, []string{"wg", "genkey"}, "")
		if err != nil {
			return "", err
		}
		// genkey's output becomes the mesh's private key: anything but one key is refused before it is kept.
		private := strings.TrimSpace(made)
		if !wire.Key32(private) {
			return "", errors.New("`wg genkey` printed no key")
		}
		if err := writePrivate(path, []byte(private+"\n")); err != nil {
			return "", err
		}
	}
	private, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	printed, err := run(ctx, []string{"wg", "pubkey"}, string(private))
	if err != nil {
		return "", err
	}
	public := strings.TrimSpace(printed)
	if !wire.Key32(public) {
		return "", errors.New("`wg pubkey` printed no key")
	}
	return public, nil
}

// WireGuardExec runs wg from PATH with this timeout. Its errors say what went wrong in words an admin acts
// on: wg missing, wg hanging, or wg failing with its own message (no key ever is in them: genkey's output
// is stdout, and stderr is all that is quoted).
func WireGuardExec(timeout time.Duration) Exec {
	return func(ctx context.Context, argv []string, stdin string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Stdin = strings.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.WaitDelay = time.Second // a child that keeps the pipes open does not hold the join
		err := cmd.Run()
		shown := strings.Join(argv, " ")
		switch {
		case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
			return "", errors.New("`wg` is missing; install wireguard-tools")
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return "", fmt.Errorf("`%s` did not finish", shown)
		case err != nil:
			return "", fmt.Errorf("`%s` failed: %s", shown, cutRunes(strings.TrimSpace(stderr.String()), 500))
		}
		return stdout.String(), nil
	}
}

// EnsureKey is the host's X25519 key, made once: the folder is created if need be, the file is 0600.
func EnsureKey(data string) ([32]byte, error) {
	path := filepath.Join(data, KeyFile)
	if _, err := os.Stat(path); err == nil {
		return LoadKey(path)
	}
	// 0700: the folder holds the host's keys and token (the installer makes it so as well).
	if err := os.MkdirAll(data, 0o700); err != nil {
		return [32]byte{}, err
	}
	key, err := fwcrypto.GenerateKey(rand.Reader)
	if err != nil {
		return [32]byte{}, err
	}
	if err := writePrivate(path, key[:]); err != nil {
		return [32]byte{}, err
	}
	return key, nil
}

// LoadKey reads the host's private key: 32 raw bytes.
func LoadKey(path string) ([32]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return [32]byte{}, err
	}
	defer clear(raw)
	if len(raw) != 32 {
		return [32]byte{}, fmt.Errorf("%s is not a host key: it must hold 32 bytes", path)
	}
	return [32]byte(raw), nil
}

// ReadToken is the host token: the trimmed content of tokenFile (or <data>/token when tokenFile is ""),
// and when that is missing or empty the trimmed FORGE_HOST_TOKEN. No prefix check.
func ReadToken(tokenFile, data string, getenv func(string) string) string {
	path := tokenFile
	if path == "" {
		path = filepath.Join(data, TokenFile)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		if content, err := os.ReadFile(path); err == nil {
			if token := strings.TrimSpace(string(content)); token != "" {
				return token
			}
		}
	}
	return strings.TrimSpace(getenv(envToken))
}

// writePrivate writes a file only its owner may read: 0600 is set before anything is in it.
func writePrivate(path string, data []byte) error {
	file, err := createPrivate(path)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}
