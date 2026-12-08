package nota

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/akbarabie/wedding-tracker/worker/internal/server"
)

var polaUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Handler melayani POST /worker/process-receipt. Isi permintaan hanya id nota. Semua data
// lain dibaca worker sendiri dari database, jadi pemanggil (walaupun memegang token yang
// sah) tidak bisa menentukan pernikahan atau path berkas.
type Handler struct {
	P   *Pemroses
	Log *slog.Logger
}

type permintaan struct {
	ReceiptID string `json:"receipt_id"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in permintaan
	if !server.BacaJSON(w, r, &in) {
		return
	}
	if !polaUUID.MatchString(in.ReceiptID) {
		server.TulisGalat(w, http.StatusBadRequest, "receipt_id harus berupa UUID")
		return
	}
	id := strings.ToLower(in.ReceiptID)

	// Pemrosesan tidak ikut dibatalkan saat pemanggil memutus koneksi. Next.js berhenti
	// menunggu setelah 50 detik, tetapi nota yang sudah diklaim harus tetap diselesaikan.
	ctx, batal := context.WithTimeout(context.WithoutCancel(r.Context()), BatasWaktuProses)
	defer batal()

	hasil, err := h.P.Proses(ctx, id)
	switch {
	case errors.Is(err, ErrTidakAdaPenyedia):
		server.TulisGalat(w, http.StatusServiceUnavailable, "Pemroses nota belum aktif karena tidak ada kunci penyedia AI")
		return
	case err != nil:
		h.log().Error("pemrosesan nota gagal", "id", server.IDPermintaan(r.Context()), "nota", id, "galat", err.Error())
		server.TulisGalat(w, http.StatusBadGateway, "Pemrosesan nota terganggu, nota akan dicoba lagi")
		return
	case hasil.Status == StatusTidakDitemukan:
		server.TulisGalat(w, http.StatusNotFound, "Nota tidak ditemukan")
		return
	}

	h.log().Info("nota diproses", "id", server.IDPermintaan(r.Context()), "nota", id,
		"hasil", string(hasil.Status), "penyedia", hasil.Penyedia)
	server.TulisJSON(w, http.StatusOK, map[string]string{"hasil": string(hasil.Status)})
}

func (h *Handler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}
