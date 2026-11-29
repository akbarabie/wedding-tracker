// Paket server merangkai handler HTTP worker: rute, otorisasi token, batas ukuran body,
// pencatatan permintaan, dan penanganan panic. Handler pemrosesan nota dan pengecekan
// reminder dititipkan dari luar supaya paket ini tidak bergantung pada logika bisnis.
package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
)

// BatasBodyBytes adalah ukuran body terbesar yang diterima endpoint worker. Isi
// permintaan hanya JSON pendek berisi id, jadi 64 KB sudah sangat longgar.
const BatasBodyBytes int64 = 64 << 10

// Opsi berisi bahan untuk membangun handler. ProsesNota dan CekReminder boleh kosong,
// dan bila kosong endpoint-nya menjawab 501 sampai diganti handler yang sebenarnya.
type Opsi struct {
	Token       string
	Log         *slog.Logger
	ProsesNota  http.Handler
	CekReminder http.Handler
}

// Baru membangun handler utama. Token kosong ditolak karena akan membuat otorisasi
// bisa ditembus dengan permintaan tanpa token.
func Baru(o Opsi) (http.Handler, error) {
	if o.Token == "" {
		return nil, errors.New("token worker tidak boleh kosong")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.ProsesNota == nil {
		o.ProsesNota = http.HandlerFunc(belumDiimplementasikan)
	}
	if o.CekReminder == nil {
		o.CekReminder = http.HandlerFunc(belumDiimplementasikan)
	}

	// Endpoint /worker wajib bertoken. Otorisasi diperiksa lebih dulu daripada pembatasan
	// body, sehingga permintaan tanpa token tidak pernah sempat dibaca isinya.
	lindungi := func(h http.Handler) http.Handler {
		return otorisasi(o.Token, o.Log)(batasBody(BatasBodyBytes)(h))
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", sehat)
	mux.Handle("POST /worker/process-receipt", lindungi(o.ProsesNota))
	mux.Handle("POST /worker/check-reminders", lindungi(o.CekReminder))
	mux.HandleFunc("/", tidakDitemukan)

	// Urutan dari luar ke dalam: id permintaan, pencatatan, pemulihan panic, header aman.
	// Pemulihan berada di dalam pencatatan supaya status 500 hasil panic ikut tercatat.
	var h http.Handler = mux
	h = headerAman(h)
	h = pemulih(o.Log)(h)
	h = catatPermintaan(o.Log)(h)
	h = beriIDPermintaan(h)
	return h, nil
}

// Endpoint kesehatan untuk health check Render. Sengaja tanpa token dan tanpa menyentuh
// database, supaya cepat dan tidak membebani kuota apa pun.
func sehat(w http.ResponseWriter, _ *http.Request) {
	TulisJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func tidakDitemukan(w http.ResponseWriter, _ *http.Request) {
	TulisGalat(w, http.StatusNotFound, "Tidak ditemukan")
}

func belumDiimplementasikan(w http.ResponseWriter, _ *http.Request) {
	TulisGalat(w, http.StatusNotImplemented, "Endpoint ini belum diimplementasikan")
}
