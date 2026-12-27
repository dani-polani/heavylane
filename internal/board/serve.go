package board

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"

	"github.com/dani-polani/heavylane/internal/config"
)

//go:embed page
var page embed.FS

// Serve shows the page on this machine until the program is stopped.
func Serve(settings config.Client, port int, notes io.Writer) error {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is taken, perhaps by another board: open http://localhost:%d or give another --port", port, port)
	}
	if err != nil {
		return err
	}
	board := newBoard()
	board.refresh(time.Now())
	go board.follow(settings)
	go func() {
		for now := range time.Tick(time.Second) {
			board.refresh(now)
		}
	}()
	fmt.Fprintf(notes, "heavylane: the board is at http://localhost:%d until you stop this command\n", port)
	return http.Serve(listener, board.handler(port))
}

func (board *Board) handler(port int) http.Handler {
	files, err := fs.Sub(page, "page")
	if err != nil {
		log.Panic(err) // The folder is built in.
	}
	routes := http.NewServeMux()
	routes.Handle("GET /", http.FileServerFS(files))
	routes.HandleFunc("GET /events", board.events)
	own := []string{fmt.Sprintf("localhost:%d", port), fmt.Sprintf("127.0.0.1:%d", port)}
	return http.HandlerFunc(func(answer http.ResponseWriter, request *http.Request) {
		// Another site can point a name of its own at this address and read the page through it.
		if request.Host != own[0] && request.Host != own[1] {
			http.Error(answer, "open http://"+own[0], http.StatusForbidden)
			return
		}
		answer.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		answer.Header().Set("Cache-Control", "no-cache")
		routes.ServeHTTP(answer, request)
	})
}

// events sends the page the queue and the statistics, each again whenever it changes.
func (board *Board) events(answer http.ResponseWriter, request *http.Request) {
	answer.Header().Set("Content-Type", "text/event-stream")
	flusher := http.NewResponseController(answer)
	var live, stats []byte
	for {
		board.mutex.Lock()
		newLive, newStats, changed := board.live, board.stats, board.changed
		board.mutex.Unlock()
		if !bytes.Equal(live, newLive) {
			live = newLive
			fmt.Fprintf(answer, "event: live\ndata: %s\n\n", live)
		}
		if !bytes.Equal(stats, newStats) {
			stats = newStats
			fmt.Fprintf(answer, "event: stats\ndata: %s\n\n", stats)
		}
		if err := flusher.Flush(); err != nil {
			return
		}
		select {
		case <-changed:
		case <-request.Context().Done():
			return
		}
	}
}
