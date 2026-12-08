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

	"errors"

	"github.com/akbarabie/wedding-tracker/worker/internal/konfigurasi"
	"github.com/akbarabie/wedding-tracker/worker/internal/llm"
	"github.com/akbarabie/wedding-tracker/worker/internal/nota"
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
	// saat nota pertama datang.
	klienDB, err := supabase.Baru(cfg.SupabaseURL, cfg.SupabaseSecretKey.Nilai())
	if err != nil {
		log.Error("klien Supabase tidak bisa dibuat", "galat", err)
		return 1
	}

	// Tanpa kunci penyedia AI, worker tetap berjalan karena reminder tidak membutuhkannya.
	// Hanya pemrosesan nota yang tidak tersedia, dan itu dicatat jelas saat start.
	rantai, err := llm.BangunRantai(cfg.LLM, log)
	switch {
	case errors.Is(err, llm.ErrTidakAdaPenyedia):
		log.Warn("tidak ada kunci penyedia AI, pemrosesan nota tidak akan tersedia")
	case err != nil:
		log.Error("rantai AI tidak bisa disusun", "galat", err)
		return 1
	default:
		log.Info("rantai AI siap", "urutan", rantai.Kunci())
	}

	// Rantai bertipe pointer yang bisa nil. Dibungkus ke antarmuka hanya bila ada, karena
	// pointer nil di dalam antarmuka tidak sama dengan antarmuka nil.
	var pembaca nota.Pembaca
	if rantai != nil {
		pembaca = rantai
	}
	pemroses := &nota.Pemroses{DB: klienDB, LLM: pembaca, Log: log}

	handler, err := server.Baru(server.Opsi{
		Token:      cfg.TokenWorker.Nilai(),
		Log:        log,
		ProsesNota: &nota.Handler{P: pemroses, Log: log},
	})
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
