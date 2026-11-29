// Perintah worker menjalankan layanan Go untuk Wedding Tracker: pemrosesan nota lewat AI
// vision dan pengecekan reminder terjadwal. Layanan ini dipanggil dari luar (Next.js dan
// cron), tidak menjalankan goroutine penjadwal sendiri, karena instance gratis di Render
// bisa tidur kapan saja.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/akbarabie/wedding-tracker/worker/internal/konfigurasi"
	"github.com/akbarabie/wedding-tracker/worker/internal/server"
	"github.com/akbarabie/wedding-tracker/worker/internal/supabase"
)

func main() {
	os.Exit(jalankan())
}

// jalankan dipisah dari main supaya semua defer sempat berjalan sebelum os.Exit.
func jalankan() int {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: tingkatLog(os.Getenv("LOG_LEVEL"))}))

	// Berkas .env hanya untuk pengembangan lokal. Di Render semua nilai datang dari
	// environment dan variabel yang sudah ada tidak pernah ditimpa berkas ini.
	if err := konfigurasi.TerapkanBerkasEnv(".env"); err != nil {
		log.Error("gagal membaca berkas .env", "galat", err)
		return 1
	}

	cfg, err := konfigurasi.Muat(os.Getenv)
	if err != nil {
		// Dicetak apa adanya karena berupa daftar masalah yang perlu dibaca utuh
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	// Klien dibuat di sini supaya alamat atau kunci yang cacat ketahuan saat start, bukan
	// saat nota pertama datang. Handler pemrosesan nota (Tugas 4) memakainya.
	if _, err := supabase.Baru(cfg.SupabaseURL, cfg.SupabaseSecretKey.Nilai()); err != nil {
		log.Error("klien Supabase tidak bisa dibuat", "galat", err)
		return 1
	}

	handler, err := server.Baru(server.Opsi{Token: cfg.TokenWorker.Nilai(), Log: log})
	if err != nil {
		log.Error("gagal menyusun server", "galat", err)
		return 1
	}

	ln, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.Port))
	if err != nil {
		log.Error("port tidak bisa dipakai", "port", cfg.Port, "galat", err)
		return 1
	}

	// Render mengirim SIGTERM saat deploy atau mematikan instance
	ctx, berhenti := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer berhenti()

	log.Info("worker berjalan", "port", cfg.Port, "supabase", cfg.SupabaseURL)
	if err := server.Jalankan(ctx, ln, handler, log, server.WaktuHentiBawaan); err != nil {
		log.Error("server berhenti karena galat", "galat", err)
		return 1
	}
	log.Info("worker berhenti")
	return 0
}

func tingkatLog(nilai string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(nilai)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
