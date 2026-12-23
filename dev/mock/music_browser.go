package main

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"

	"iglo/internal/agent"
)

// The mock's sign in browser shows a still screen over a small VNC server
// (RFB 3.8, no security, raw pixels), so the page can be tried without
// Chromium. Save signs in the mock account. The switch
// music-browser-signed-out makes the save fail as if no one signed in.
func addMusicBrowserRoutes(mux *http.ServeMux, account string) {
	var mu sync.Mutex
	open := false
	mux.HandleFunc("POST /v1/music/{vmid}/youtube-browser", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		open = true
		mu.Unlock()
		time.Sleep(time.Second)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /v1/music/{vmid}/youtube-browser", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		open = false
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /v1/music/{vmid}/youtube-browser/save", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		wasOpen := open
		open = false
		mu.Unlock()
		time.Sleep(2 * time.Second)
		switch {
		case !wasOpen:
			http.Error(w, agent.ErrMusicBrowserClosed.Error(), http.StatusBadRequest)
		case exists(statePath("music-browser-signed-out")):
			http.Error(w, "The browser is not signed in to YouTube. Open it again and sign in first.", http.StatusBadRequest)
		default:
			os.Remove(statePath("music-account-renew"))
			os.WriteFile(account, []byte("saved\n"), 0600)
			writeJSON(w, agent.MusicAccountResult{Applied: true})
		}
	})
	mux.HandleFunc("GET /v1/music/{vmid}/youtube-browser/view", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isOpen := open
		mu.Unlock()
		if !isOpen {
			http.Error(w, agent.ErrMusicBrowserClosed.Error(), http.StatusConflict)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		serveFakeVNC(r.Context(), websocket.NetConn(r.Context(), conn, websocket.MessageBinary))
	})
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// serveFakeVNC answers a VNC client with a grey 1280x800 screen and a blue
// bar where a sign in form would be. It ignores input.
func serveFakeVNC(ctx context.Context, c io.ReadWriteCloser) {
	defer c.Close()
	const width, height = 1280, 800
	read := func(n int) []byte {
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			return nil
		}
		return b
	}
	c.Write([]byte("RFB 003.008\n"))
	if read(12) == nil {
		return
	}
	c.Write([]byte{1, 1}) // one security type: none
	if read(1) == nil {
		return
	}
	c.Write([]byte{0, 0, 0, 0})
	if read(1) == nil {
		return
	}
	name := "Iglo sign in (mock)"
	init := binary.BigEndian.AppendUint16(nil, width)
	init = binary.BigEndian.AppendUint16(init, height)
	// 32 bits per pixel, depth 24, little endian, true colour, 255 per
	// channel, red at bit 16, green at 8, blue at 0.
	init = append(init, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0)
	init = binary.BigEndian.AppendUint32(init, uint32(len(name)))
	c.Write(append(init, name...))

	shift := [3]byte{16, 8, 0}
	for ctx.Err() == nil {
		kind := read(1)
		if kind == nil {
			return
		}
		switch kind[0] {
		case 0: // SetPixelFormat
			f := read(19)
			if f == nil {
				return
			}
			shift = [3]byte{f[13], f[14], f[15]}
		case 2: // SetEncodings
			h := read(3)
			if h == nil || read(int(binary.BigEndian.Uint16(h[1:]))*4) == nil {
				return
			}
		case 3: // FramebufferUpdateRequest
			req := read(9)
			if req == nil {
				return
			}
			if req[0] == 1 {
				continue // only full updates: the screen never changes
			}
			frame := []byte{0, 0, 0, 1, 0, 0, 0, 0}
			frame = binary.BigEndian.AppendUint16(frame, width)
			frame = binary.BigEndian.AppendUint16(frame, height)
			frame = append(frame, 0, 0, 0, 0)
			pixel := func(r, g, b uint32) []byte {
				return binary.LittleEndian.AppendUint32(nil, r<<shift[0]|g<<shift[1]|b<<shift[2])
			}
			grey, blue := pixel(236, 236, 236), pixel(26, 115, 232)
			pixels := make([]byte, 0, width*height*4)
			for y := range height {
				for x := range width {
					if y > 360 && y < 420 && x > 440 && x < 840 {
						pixels = append(pixels, blue...)
					} else {
						pixels = append(pixels, grey...)
					}
				}
			}
			// Pieces of 32 KiB, like the agent: the manager takes at most
			// 64 KiB a message.
			for data := append(frame, pixels...); len(data) > 0; {
				n := min(len(data), 32<<10)
				if _, err := c.Write(data[:n]); err != nil {
					return
				}
				data = data[n:]
			}
		case 4: // KeyEvent
			if read(7) == nil {
				return
			}
		case 5: // PointerEvent
			if read(5) == nil {
				return
			}
		case 6: // ClientCutText
			h := read(7)
			if h == nil || read(int(binary.BigEndian.Uint32(h[3:]))) == nil {
				return
			}
		default:
			return
		}
	}
}
