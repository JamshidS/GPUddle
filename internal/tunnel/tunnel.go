// Package tunnel joins two byte streams. Model traffic runs through it, so
// llama.cpp's own unprotected port never leaves the machine.
package tunnel

import "io"

// Protocol is the HTTP Upgrade token of a tunnel.
const Protocol = "gpuddle-tunnel"

// Pipe copies both ways until one side ends, then closes both.
func Pipe(a, b io.ReadWriteCloser) {
	done := make(chan struct{}, 2)
	cp := func(dst io.Writer, src io.Reader) {
		io.Copy(dst, src)
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	a.Close()
	b.Close()
	<-done
}
