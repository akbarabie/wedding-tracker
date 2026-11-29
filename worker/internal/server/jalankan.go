package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// WaktuHentiBawaan adalah batas menunggu permintaan yang sedang berjalan saat worker
// dimatikan. Render mengirim SIGTERM lalu menunggu beberapa saat sebelum mematikan paksa.
const WaktuHentiBawaan = 15 * time.Second

// Jalankan melayani permintaan di listener sampai ctx dibatalkan, lalu mematikan server
// dengan rapi: permintaan yang sedang berjalan diberi waktu selesai, yang baru ditolak.
//
// Batas waktu server sengaja ketat untuk menahan koneksi lambat (slowloris). WriteTimeout
// 70 detik lebih panjang dari batas 50 detik yang ditunggu Next.js saat memicu worker,
// jadi jawaban pemrosesan nota yang lama tetap sempat terkirim.
func Jalankan(ctx context.Context, ln net.Listener, h http.Handler, log *slog.Logger, waktuHenti time.Duration) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      70 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	selesai := make(chan error, 1)
	go func() { selesai <- srv.Serve(ln) }()

	select {
	case err := <-selesai:
		return err
	case <-ctx.Done():
	}

	log.Info("menerima sinyal berhenti, menunggu permintaan yang berjalan")
	ctxHenti, batal := context.WithTimeout(context.Background(), waktuHenti)
	defer batal()
	if err := srv.Shutdown(ctxHenti); err != nil {
		_ = srv.Close()
		return fmt.Errorf("server tidak berhenti tuntas: %w", err)
	}
	if err := <-selesai; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
