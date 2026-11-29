package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type kunciKonteks struct{}

// IDPermintaan mengambil id unik permintaan dari konteks, untuk dicantumkan di log
// handler supaya satu permintaan bisa ditelusuri dari awal sampai akhir.
func IDPermintaan(ctx context.Context) string {
	id, _ := ctx.Value(kunciKonteks{}).(string)
	return id
}

// beriIDPermintaan selalu membuat id sendiri dan tidak memercayai header dari luar,
// karena nilai dari luar bisa dipakai menyisipkan baris palsu ke log.
func beriIDPermintaan(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			TulisGalat(w, http.StatusInternalServerError, "Terjadi kesalahan di server")
			return
		}
		id := hex.EncodeToString(b[:])
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), kunciKonteks{}, id)))
	})
}

// penulisStatus mencatat status dan jumlah byte yang ditulis handler, untuk dilaporkan di log.
type penulisStatus struct {
	http.ResponseWriter
	status  int
	byte    int
	menulis bool
}

func (p *penulisStatus) WriteHeader(status int) {
	if !p.menulis {
		p.status = status
		p.menulis = true
	}
	p.ResponseWriter.WriteHeader(status)
}

func (p *penulisStatus) Write(b []byte) (int, error) {
	if !p.menulis {
		p.WriteHeader(http.StatusOK)
	}
	n, err := p.ResponseWriter.Write(b)
	p.byte += n
	return n, err
}

// Unwrap membuat http.ResponseController tetap bisa menjangkau penulis aslinya
func (p *penulisStatus) Unwrap() http.ResponseWriter { return p.ResponseWriter }

// catatPermintaan mencatat satu baris per permintaan. Yang dicatat hanya metode, path,
// status, ukuran, dan durasi. Header, query, dan body tidak pernah dicatat, karena bisa
// memuat token atau data pengguna. Health check dicatat di tingkat debug supaya log
// tidak penuh oleh pengecekan Render yang berulang.
func catatPermintaan(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mulai := time.Now()
			pw := &penulisStatus{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(pw, r)

			tingkat := slog.LevelInfo
			if r.URL.Path == "/healthz" {
				tingkat = slog.LevelDebug
			}
			log.Log(r.Context(), tingkat, "permintaan selesai",
				"id", IDPermintaan(r.Context()),
				"metode", r.Method,
				"path", r.URL.Path,
				"status", pw.status,
				"byte", pw.byte,
				"durasi_ms", time.Since(mulai).Milliseconds(),
			)
		})
	}
}

// pemulih menangkap panic di handler supaya satu permintaan yang bermasalah tidak
// mematikan seluruh proses. Pengguna hanya menerima pesan umum, rincian ada di log.
func pemulih(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				nilai := recover()
				if nilai == nil {
					return
				}
				// ErrAbortHandler adalah sinyal sengaja dari net/http, bukan galat
				if nilai == http.ErrAbortHandler {
					panic(nilai)
				}
				// Hanya jenis panic yang dicatat, bukan nilainya yang bisa memuat data
				log.Error("panic di handler",
					"id", IDPermintaan(r.Context()),
					"jenis", fmt.Sprintf("%T", nilai),
					"stack", string(debug.Stack()),
				)
				if pw, ok := w.(*penulisStatus); !ok || !pw.menulis {
					TulisGalat(w, http.StatusInternalServerError, "Terjadi kesalahan di server")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

func headerAman(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// otorisasi menuntut header "Authorization: Bearer <token>". Perbandingan dilakukan pada
// hash SHA-256 kedua sisi dengan subtle.ConstantTimeCompare. Hash membuat panjang input
// sama, sehingga waktu perbandingan tidak membocorkan panjang atau awalan token yang benar.
// Token yang kurang, salah, atau berformat aneh dijawab sama persis, supaya penyerang
// tidak bisa membedakan penyebabnya.
func otorisasi(token string, log *slog.Logger) func(http.Handler) http.Handler {
	hashToken := sha256.Sum256([]byte(token))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if terima, ok := ambilBearer(r.Header.Get("Authorization")); ok {
				hashTerima := sha256.Sum256([]byte(terima))
				if subtle.ConstantTimeCompare(hashTerima[:], hashToken[:]) == 1 {
					next.ServeHTTP(w, r)
					return
				}
			}
			log.Warn("otorisasi gagal", "id", IDPermintaan(r.Context()), "path", r.URL.Path)
			w.Header().Set("WWW-Authenticate", `Bearer realm="worker"`)
			TulisGalat(w, http.StatusUnauthorized, "Tidak berwenang")
		})
	}
}

func ambilBearer(header string) (string, bool) {
	skema, nilai, ada := strings.Cut(header, " ")
	if !ada || !strings.EqualFold(skema, "Bearer") {
		return "", false
	}
	nilai = strings.TrimSpace(nilai)
	if nilai == "" || strings.ContainsAny(nilai, " \t") {
		return "", false
	}
	return nilai, true
}

// batasBody menolak body yang lebih besar dari batas. Ukuran yang diumumkan lewat
// Content-Length ditolak lebih awal, dan sisanya dijaga MaxBytesReader untuk body yang
// dikirim bertahap tanpa Content-Length.
func batasBody(batas int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > batas {
				TulisGalat(w, http.StatusRequestEntityTooLarge, "Isi permintaan terlalu besar")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, batas)
			next.ServeHTTP(w, r)
		})
	}
}
