package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Putusan adalah saran untuk pemanggil setelah seluruh rantai gagal.
type Putusan int

const (
	// PutusanTunda: kegagalannya bersifat sementara atau penyedia yang mampu sedang
	// istirahat. Biarkan nota menunggu dan coba lagi nanti.
	PutusanTunda Putusan = iota + 1
	// PutusanGagal: setiap penyedia yang dicoba menolak isi berkasnya atau menjawab
	// dengan keluaran rusak, dan tidak ada yang tertunda. Mengulang tidak akan membantu.
	PutusanGagal
)

// StatusPercobaan menggambarkan nasib satu penyedia pada satu permintaan.
type StatusPercobaan int

const (
	PercobaanBerhasil StatusPercobaan = iota + 1
	PercobaanGagal
	PercobaanDilewati
)

// Alasan sebuah penyedia dilewati tanpa dipanggil.
const (
	AlasanTidakMampu = "tidak mampu membaca berkas ini"
	AlasanSirkuit    = "sedang diistirahatkan"
	AlasanKuotaLokal = "jatah harian lokal habis"
	AlasanWaktu      = "waktu tersisa terlalu pendek"
)

// Percobaan mencatat apa yang terjadi pada satu penyedia dalam satu permintaan.
type Percobaan struct {
	Kunci  string
	Status StatusPercobaan
	Jenis  Jenis
	Alasan string
	Galat  error
}

// GalatRantai dikembalikan bila tidak satu pun penyedia berhasil.
type GalatRantai struct {
	Percobaan []Percobaan
}

func (g *GalatRantai) Error() string {
	bagian := make([]string, 0, len(g.Percobaan))
	for _, p := range g.Percobaan {
		switch p.Status {
		case PercobaanDilewati:
			bagian = append(bagian, fmt.Sprintf("%s dilewati (%s)", p.Kunci, p.Alasan))
		case PercobaanGagal:
			bagian = append(bagian, fmt.Sprintf("%s gagal (%s)", p.Kunci, p.Jenis))
		}
	}
	if len(bagian) == 0 {
		return "llm: tidak ada penyedia yang tersedia"
	}
	return "llm: semua penyedia gagal atau dilewati: " + strings.Join(bagian, "; ")
}

// Putusan menyarankan tindakan. Gagal hanya bila ada penyedia yang benar-benar dicoba,
// semuanya menolak isi berkas atau menjawab rusak, dan tidak ada penyedia lain yang
// ditunda karena istirahat atau jatah. Selebihnya sifatnya sementara.
func (g *GalatRantai) Putusan() Putusan {
	dicoba := 0
	for _, p := range g.Percobaan {
		switch p.Status {
		case PercobaanGagal:
			if p.Jenis != JenisDitolak && p.Jenis != JenisKeluaranBuruk {
				return PutusanTunda
			}
			dicoba++
		case PercobaanDilewati:
			if p.Alasan != AlasanTidakMampu {
				return PutusanTunda
			}
		}
	}
	if dicoba == 0 {
		return PutusanTunda
	}
	return PutusanGagal
}

// OpsiRantai bersifat opsional.
type OpsiRantai struct {
	Log *slog.Logger
	// Sekarang bisa diganti dengan jam palsu di pengujian
	Sekarang func() time.Time
	// BatasHarian adalah jatah lokal per kunci penyedia per hari UTC. Nol atau tidak
	// ada berarti tidak dibatasi dan hanya mengandalkan jawaban 429 dari penyedia.
	// Hitungannya di memori dan kembali nol saat worker restart, jadi sifatnya hanya
	// penghemat panggilan yang pasti ditolak, bukan sumber kebenaran kuota.
	BatasHarian map[string]int
	// WaktuSisaMin: penyedia tidak dicoba bila batas waktu konteks tinggal lebih pendek dari ini
	WaktuSisaMin time.Duration
}

// Langkah istirahat saat kena 429 berulang tanpa Retry-After. Naik bertahap dan kembali
// ke awal setelah satu panggilan berhasil.
var langkahIstirahat = []time.Duration{
	30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour,
}

const (
	istirahatHarian      = 30 * time.Minute
	istirahatKonfigurasi = 10 * time.Minute
	istirahatSementara   = 30 * time.Second
	gagalBeruntunMaks    = 3
)

type entri struct {
	p           Penyedia
	kunci       string
	batasHarian int

	mu            sync.Mutex
	bukaSampai    time.Time
	gagalBeruntun int
	tingkat       int
	hari          string
	hitung        int
}

// Rantai mencoba penyedia berurutan sampai ada yang berhasil. Aman dipakai bersamaan.
type Rantai struct {
	entri        []*entri
	log          *slog.Logger
	sekarang     func() time.Time
	waktuSisaMin time.Duration
}

// BaruRantai menyusun rantai menurut urutan penyedia yang diberikan.
func BaruRantai(penyedia []Penyedia, opsi OpsiRantai) (*Rantai, error) {
	if len(penyedia) == 0 {
		return nil, errors.New("llm: rantai butuh minimal satu penyedia")
	}
	r := &Rantai{log: opsi.Log, sekarang: opsi.Sekarang, waktuSisaMin: opsi.WaktuSisaMin}
	if r.log == nil {
		r.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if r.sekarang == nil {
		r.sekarang = time.Now
	}
	if r.waktuSisaMin <= 0 {
		r.waktuSisaMin = 3 * time.Second
	}
	sudah := map[string]bool{}
	for _, p := range penyedia {
		if p == nil {
			return nil, errors.New("llm: penyedia nil di rantai")
		}
		k := Kunci(p)
		if sudah[k] {
			return nil, fmt.Errorf("llm: penyedia %s terdaftar lebih dari sekali", k)
		}
		sudah[k] = true
		r.entri = append(r.entri, &entri{p: p, kunci: k, batasHarian: opsi.BatasHarian[k]})
	}
	return r, nil
}

// Kunci mengembalikan daftar penyedia sesuai urutan rantai, untuk dicatat saat start.
func (r *Rantai) Kunci() []string {
	hasil := make([]string, len(r.entri))
	for i, e := range r.entri {
		hasil[i] = e.kunci
	}
	return hasil
}

// Penyedia mengembalikan salinan daftar penyedia sesuai urutan, untuk alat pemeriksa yang
// ingin mencoba tiap penyedia secara terpisah.
func (r *Rantai) Penyedia() []Penyedia {
	hasil := make([]Penyedia, len(r.entri))
	for i, e := range r.entri {
		hasil[i] = e.p
	}
	return hasil
}

// Hasilkan menjalankan permintaan lewat rantai. Pembatalan atau batas waktu konteks
// menghentikan rantai seketika dan dikembalikan apa adanya, tidak dianggap kegagalan penyedia.
func (r *Rantai) Hasilkan(ctx context.Context, p Permintaan) (*Hasil, error) {
	if err := p.validasi(); err != nil {
		return nil, err
	}
	var catatan []Percobaan

	for i, e := range r.entri {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sekarang := r.sekarang()

		if batas, ada := ctx.Deadline(); ada && batas.Sub(sekarang) < r.waktuSisaMin {
			catatan = append(catatan, lewati(e, AlasanWaktu))
			continue
		}
		if p.Berkas != nil && !e.p.Mampu(p.Berkas.MIME, len(p.Berkas.Isi)) {
			catatan = append(catatan, lewati(e, AlasanTidakMampu))
			continue
		}
		if alasan := e.periksaDanHitung(sekarang); alasan != "" {
			r.log.Debug("penyedia dilewati", "penyedia", e.kunci, "alasan", alasan)
			catatan = append(catatan, lewati(e, alasan))
			continue
		}

		ctxPercobaan, selesaiPercobaan := r.konteksPercobaan(ctx, sekarang, len(r.entri)-i-1)
		hasil, err := e.p.Hasilkan(ctxPercobaan, p)
		selesaiPercobaan()
		if err == nil && p.Validasi != nil {
			if verr := p.Validasi(hasil.JSON); verr != nil {
				err = &Galat{Penyedia: e.p.Nama(), Model: e.p.Model(), Jenis: JenisKeluaranBuruk,
					Pesan: bersihkanPesan("jawaban ditolak validasi: "+verr.Error(), "")}
			}
		}
		if err == nil {
			e.catatSukses()
			r.log.Info("penyedia AI menjawab", "penyedia", e.kunci, "durasi_ms", hasil.Durasi.Milliseconds(),
				"token_masuk", hasil.TokenMasuk, "token_keluar", hasil.TokenKeluar, "percobaan_gagal", len(catatan))
			return hasil, nil
		}
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}

		var galat *Galat
		if !errors.As(err, &galat) {
			// Galat tak terduga diperlakukan sebagai gangguan sementara. Bila penyebabnya jatah
			// waktu percobaan habis (konteks induk masih hidup), pesannya dibuat jelas.
			pesan := "galat tak terduga"
			if errors.Is(ctxPercobaan.Err(), context.DeadlineExceeded) {
				pesan = "melewati jatah waktu percobaan"
			}
			galat = &Galat{Penyedia: e.p.Nama(), Model: e.p.Model(), Jenis: JenisSementara, Pesan: pesan}
		}
		istirahat := e.catatGalat(galat, r.sekarang())
		r.logGalat(e, galat, istirahat)
		catatan = append(catatan, Percobaan{Kunci: e.kunci, Status: PercobaanGagal, Jenis: galat.Jenis, Galat: galat})
	}
	return nil, &GalatRantai{Percobaan: catatan}
}

// konteksPercobaan membatasi waktu satu percobaan bila konteks induk punya batas waktu dan
// masih ada penyedia sesudahnya: percobaan itu hanya boleh memakai separuh sisa waktu.
// Tanpa ini, satu penyedia yang menggantung sampai timeout kliennya sendiri (puluhan detik)
// menghabiskan seluruh batas waktu dan penyedia cadangan tidak pernah sempat dicoba.
// Penyedia terakhir boleh memakai seluruh sisa waktu.
func (r *Rantai) konteksPercobaan(ctx context.Context, sekarang time.Time, sisaEntri int) (context.Context, context.CancelFunc) {
	batas, ada := ctx.Deadline()
	if !ada || sisaEntri <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, batas.Sub(sekarang)/2)
}

func lewati(e *entri, alasan string) Percobaan {
	return Percobaan{Kunci: e.kunci, Status: PercobaanDilewati, Alasan: alasan}
}

func (r *Rantai) logGalat(e *entri, g *Galat, istirahat time.Duration) {
	atribut := []any{"penyedia", e.kunci, "jenis", g.Jenis.String(), "status", g.Status, "pesan", g.Pesan}
	if istirahat > 0 {
		atribut = append(atribut, "istirahat", istirahat.String())
	}
	if g.Jenis == JenisKonfigurasi {
		// Tidak akan sembuh sendiri dan butuh perhatian pemilik
		r.log.Error("penyedia AI bermasalah di konfigurasi", atribut...)
		return
	}
	r.log.Warn("penyedia AI gagal, mencoba berikutnya", atribut...)
}

// periksaDanHitung mengembalikan alasan bila penyedia harus dilewati. Bila boleh dipakai
// dan memiliki jatah lokal, satu jatah langsung dihitung (dibatalkan lagi bila hasilnya 429).
func (e *entri) periksaDanHitung(sekarang time.Time) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sekarang.Before(e.bukaSampai) {
		return AlasanSirkuit
	}
	if e.batasHarian > 0 {
		hari := sekarang.UTC().Format("2006-01-02")
		if e.hari != hari {
			e.hari, e.hitung = hari, 0
		}
		if e.hitung >= e.batasHarian {
			return AlasanKuotaLokal
		}
		e.hitung++
	}
	return ""
}

func (e *entri) catatSukses() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gagalBeruntun, e.tingkat = 0, 0
	e.bukaSampai = time.Time{}
}

// catatGalat memperbarui keadaan sirkuit dan mengembalikan lama istirahat (nol bila tidak ada).
func (e *entri) catatGalat(g *Galat, sekarang time.Time) time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()

	var istirahat time.Duration
	switch g.Jenis {
	case JenisBatas:
		// Panggilan yang ditolak 429 tidak memakai kuota penyedia, jadi jatah lokal dikembalikan
		if e.batasHarian > 0 && e.hitung > 0 {
			e.hitung--
		}
		istirahat = g.Tunggu
		if istirahat <= 0 {
			istirahat = langkahIstirahat[min(e.tingkat, len(langkahIstirahat)-1)]
			e.tingkat++
		}
		if g.HarianHabis && istirahat < istirahatHarian {
			istirahat = istirahatHarian
		}
	case JenisSementara:
		e.gagalBeruntun++
		if e.gagalBeruntun >= gagalBeruntunMaks {
			istirahat = istirahatSementara
			e.gagalBeruntun = 0
		}
	case JenisKonfigurasi:
		istirahat = istirahatKonfigurasi
	}
	if istirahat > batasTungguMaks {
		istirahat = batasTungguMaks
	}
	if istirahat > 0 {
		e.bukaSampai = sekarang.Add(istirahat)
	}
	return istirahat
}
