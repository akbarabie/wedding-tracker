package server

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
)

// TulisJSON menulis respons JSON. Galat saat menulis diabaikan dengan sengaja, karena
// satu-satunya penyebab realistis adalah klien yang sudah memutus koneksi.
func TulisJSON(w http.ResponseWriter, status int, isi any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(isi)
}

// TulisGalat menulis galat dengan bentuk {"galat": "..."} yang sama dengan route Next.js.
func TulisGalat(w http.ResponseWriter, status int, pesan string) {
	TulisJSON(w, status, map[string]string{"galat": pesan})
}

// BacaJSON membaca body permintaan ke tujuan dengan aturan ketat: Content-Type harus
// application/json, field yang tidak dikenal ditolak, dan tidak boleh ada data setelah
// objek JSON. Bila gagal, respons galat sudah ditulis dan hasilnya false, sehingga
// pemanggil cukup berhenti. Body harus sudah dibatasi oleh middleware batasBody.
func BacaJSON(w http.ResponseWriter, r *http.Request, tujuan any) bool {
	jenis, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || jenis != "application/json" {
		TulisGalat(w, http.StatusUnsupportedMediaType, "Content-Type harus application/json")
		return false
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(tujuan); err != nil {
		galatBody(w, err)
		return false
	}

	var sisa json.RawMessage
	if err := dec.Decode(&sisa); !errors.Is(err, io.EOF) {
		if err != nil {
			galatBody(w, err)
		} else {
			TulisGalat(w, http.StatusBadRequest, "Isi permintaan memuat data tambahan")
		}
		return false
	}
	return true
}

func galatBody(w http.ResponseWriter, err error) {
	var terlaluBesar *http.MaxBytesError
	if errors.As(err, &terlaluBesar) {
		TulisGalat(w, http.StatusRequestEntityTooLarge, "Isi permintaan terlalu besar")
		return
	}
	// Pesan decoder sengaja tidak diteruskan, karena bisa memuat potongan isi permintaan
	TulisGalat(w, http.StatusBadRequest, "Isi permintaan bukan JSON yang valid")
}
