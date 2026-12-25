package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

func (c Config) dialSSH(ctx context.Context, gateway, target, password string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	check, err := hostKeyCallback()
	if err != nil {
		return nil, err
	}

	var dialer net.Dialer
	var auth ssh.AuthMethod
	var socket net.Conn
	switch {
	case c.KeyFile != "":
		path := c.KeyFile
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			path = filepath.Join(home, rest)
		}
		auth, err = privateKeyAuth(path, password)
		if err != nil {
			return nil, err
		}
	case password != "":
		auth = ssh.Password(password)
	default:
		addr := os.Getenv("SSH_AUTH_SOCK")
		if addr == "" {
			return nil, errors.New("未设置 SSH_AUTH_SOCK，请提供 SSH 密码或私钥")
		}
		socket, err = dialer.DialContext(ctx, "unix", addr)
		if err != nil {
			return nil, fmt.Errorf("无法连接 SSH Agent：%w", err)
		}
		defer socket.Close()
		auth = ssh.PublicKeysCallback(agent.NewClient(socket).Signers)
	}

	raw, err := dialer.DialContext(ctx, "tcp", gateway)
	if err != nil {
		return nil, fmt.Errorf("无法连接 SSH 网关：%w", err)
	}
	// Both the handshake and channel open can block, including on an agent.
	stop := context.AfterFunc(ctx, func() {
		raw.Close()
		if socket != nil {
			socket.Close()
		}
	})
	cfg := &ssh.ClientConfig{
		User: strings.TrimSpace(c.User), Auth: []ssh.AuthMethod{auth}, HostKeyCallback: check,
		// Follow OpenSSH's preference for Ed25519. Otherwise a multi-key
		// server can present ECDSA even when known_hosts has its Ed25519 key.
		HostKeyAlgorithms: []string{
			ssh.CertAlgoED25519v01, ssh.CertAlgoECDSA256v01, ssh.CertAlgoECDSA384v01, ssh.CertAlgoECDSA521v01,
			ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01,
			ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
		},
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, gateway, cfg)
	if err != nil {
		stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var revoked *knownhosts.RevokedError
		if errors.As(err, &revoked) {
			return nil, fmt.Errorf("SSH 主机密钥已被撤销，已拒绝连接：%w", err)
		}
		return nil, fmt.Errorf("SSH 握手或认证失败：%w", err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	stream, err := client.Dial("tcp", target)
	if !stop() || err != nil {
		client.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("SSH 网关无法连接 VNC 目标：%w", err)
	}
	return sshTunnel(client, stream), nil
}

func privateKeyAuth(path, password string) (ssh.AuthMethod, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("无法打开 SSH 私钥：%w", err)
	}
	defer f.Close()
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	defer clear(data)
	if err != nil {
		return nil, fmt.Errorf("无法读取 SSH 私钥：%w", err)
	}
	if len(data) > limit {
		return nil, errors.New("SSH 私钥文件超过 1 MiB，请检查路径")
	}
	signer, err := ssh.ParsePrivateKey(data)
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		if password == "" {
			return nil, errors.New("SSH 私钥已加密，请输入解锁口令")
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(password))
	}
	if err != nil {
		return nil, fmt.Errorf("无法解析或解锁 SSH 私钥：%w", err)
	}
	return ssh.PublicKeys(signer), nil
}

// SSH channels lack deadlines. net.Pipe provides resettable read and write
// deadlines without expiring the SSH transport's background reader.
type sshConn struct {
	net.Conn
	client *ssh.Client
}

func (c *sshConn) Close() error {
	// Wake both copies even if they are blocked inside SSH flow control.
	c.client.Close()
	return c.Conn.Close()
}

func sshTunnel(client *ssh.Client, stream net.Conn) net.Conn {
	local, relay := net.Pipe()
	pump := func(dst, src net.Conn) {
		io.Copy(dst, src)
		relay.Close()
		client.Close()
	}
	go pump(relay, stream)
	go pump(stream, relay)
	return &sshConn{local, client}
}
