package main

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// Each frame starts with a two-byte length. A zero length announces a
// window size (host -> guest) or an exit status (guest -> host).
func readOutput(r io.Reader) (int, error) {
	var header [2]byte
	for {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return 1, fmt.Errorf("guest disconnected: %w", err)
		}
		length := binary.BigEndian.Uint16(header[:])
		if length == 0 {
			_, err := io.ReadFull(r, header[:1])
			return int(header[0]), err
		}
		if _, err := io.CopyN(os.Stdout, r, int64(length)); err != nil {
			return 1, err
		}
	}
}

func writeInput(conn net.Conn) error {
	var buf [16386]byte
	for {
		n, err := os.Stdin.Read(buf[2:])
		if errors.Is(err, io.EOF) {
			_, err := conn.Write([]byte{0, 1, 4}) // PTY EOF (Ctrl+D).
			return err
		}
		if err != nil {
			return err
		}
		binary.BigEndian.PutUint16(buf[:], uint16(n))
		if _, err := conn.Write(buf[:n+2]); err != nil {
			return err
		}
	}
}

func resize(conn net.Conn) error {
	width, height, err := term.GetSize(0)
	if err != nil || width == 0 || height == 0 {
		return err
	}
	var buf [6]byte
	binary.BigEndian.PutUint16(buf[2:], uint16(height))
	binary.BigEndian.PutUint16(buf[4:], uint16(width))
	_, err = conn.Write(buf[:])
	return err
}

func attach(conn net.Conn, stop <-chan os.Signal) (int, error) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT 5000\n"); err != nil {
		return 1, err
	}
	r := bufio.NewReader(conn)
	reply, err := r.ReadString('\n')
	if err != nil || !strings.HasPrefix(reply, "OK ") {
		return 1, fmt.Errorf("guest terminal connection failed: %q (%v)", reply, err)
	}
	if err := binary.Write(conn, binary.BigEndian, time.Now().UnixNano()); err != nil {
		return 1, err
	}
	conn.SetDeadline(time.Time{})
	winch := make(chan os.Signal, 1)
	if term.IsTerminal(0) {
		saved, err := term.MakeRaw(0)
		if err != nil {
			return 1, err
		}
		defer term.Restore(0, saved)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		if err := resize(conn); err != nil {
			return 1, err
		}
	}
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 2)
	go func() {
		status, err := readOutput(r)
		done <- result{status, err}
	}()
	go func() {
		if err := writeInput(conn); err != nil {
			done <- result{1, err}
		}
	}()
	for {
		select {
		case sig := <-stop:
			return 128 + int(sig.(syscall.Signal)), nil
		case res := <-done:
			return res.code, res.err
		case <-winch:
			if err := resize(conn); err != nil {
				return 1, err
			}
		}
	}
}
