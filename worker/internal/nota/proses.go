package nota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/akbarabie/wedding-tracker/worker/internal/llm"
	"github.com/akbarabie/wedding-tracker/worker/internal/supabase"
)

// Basis adalah bagian klien Supabase yang dipakai pemroses. Berupa antarmuka supaya
// pengujian bisa memakai klien sungguhan yang diarahkan ke server palsu.
type Basis interface {
	Pilih(ctx context.Context, tabel string, query url.Values, hasil any) error
	Sisipkan(ctx context.Context, tabel string, isi any, hasil any) error
	Perbarui(ctx context.Context, tabel string, filter url.Values, isi any, hasil any) error
	Hapus(ctx context.Context, tabel string, filter url.Values) error
	UnduhObjek(ctx context.Context, bucket, path string, batas int64) ([]byte, string, error)
	HapusObjek(ctx context.Context, bucket string, paths ...string) error
}

// Pembaca adalah rantai penyedia AI (llm.Rantai)
type Pembaca interface {
	Hasilkan(ctx context.Context, p llm.Permintaan) (*llm.Hasil, error)
}

// ErrTidakAdaPenyedia dikembalikan bila tidak ada penyedia AI yang aktif
var ErrTidakAdaPenyedia = errors.New("nota: tidak ada penyedia AI yang aktif")

// Status adalah hasil pemrosesan satu nota.
type Status string

const (
	StatusSelesai        Status = "selesai"         // draf pengeluaran dibuat
	StatusBukanNota      Status = "bukan_nota"      // berkas dan baris dihapus, pemberitahuan dibuat
	StatusGagal          Status = "gagal"           // nota ditandai gagal dengan pesan untuk pengguna
	StatusDitunda        Status = "ditunda"         // dikembalikan ke menunggu, dicoba lagi nanti
	StatusSudahDiproses  Status = "sudah_diproses"  // nota bukan lagi berstatus menunggu
	StatusTidakDitemukan Status = "tidak_ditemukan" // id nota tidak ada
)

// Hasil adalah ringkasan pemrosesan. Penyedia diisi bila ada yang menjawab.
type Hasil struct {
	Status   Status
	Penyedia string
}

// Batas waktu. Total 55 detik sengaja di bawah WriteTimeout server (70 detik) dan di atas
// batas 50 detik yang ditunggu Next.js. Pemrosesan tidak dibatalkan saat Next.js berhenti
// menunggu, supaya nota tidak tertinggal setengah jalan.
const (
	BatasWaktuProses = 55 * time.Second
	BatasWaktuLLM    = 40 * time.Second
	waktuDB          = 10 * time.Second
	waktuPemulihan   = 10 * time.Second
)

// Pesan untuk pengguna. Ditampilkan apa adanya di halaman Nota, jadi berbahasa awam dan
// tidak memuat rincian teknis.
const (
	pesanTidakTerbaca  = "Nota belum bisa dibaca otomatis. Coba foto ulang dengan cahaya lebih terang, atau catat pengeluarannya secara manual."
	pesanBerkasHilang  = "Berkas nota tidak ditemukan. Silakan unggah ulang."
	pesanFormat        = "Format berkas tidak dikenali. Gunakan foto JPG, PNG, WEBP, HEIC, atau PDF."
	pesanTerlaluBesar  = "Ukuran berkas terlalu besar. Maksimal 4 MB."
	pesanBerkasTakSah  = "Berkas nota tidak valid. Silakan unggah ulang."
	pesanGagalSimpan   = "Draf pengeluaran belum bisa disimpan. Coba proses ulang, atau catat pengeluarannya secara manual."
	pesanGagalHapus    = "Foto ini tampaknya bukan nota, tetapi berkasnya belum bisa dihapus otomatis. Hapus manual dari daftar nota."
	pesanBukanNotaAwal = "Foto yang diunggah tampaknya bukan nota, jadi sudah dihapus."
)

var (
	// Path berkas selalu <id pernikahan>/<id berkas>.<ekstensi>, bentuk yang sama dengan
	// yang dijaga trigger database. Diperiksa ulang di sini karena path dibaca dari
	// kolom yang bisa diubah pengguna.
	polaPath = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.(jpg|jpeg|png|webp|heic|pdf)$`)
)

// Pemroses memproses nota satu per satu. Aman dipakai bersamaan: klaim atomik di database
// memastikan satu nota hanya diproses satu pemroses.
type Pemroses struct {
	DB       Basis
	LLM      Pembaca
	Log      *slog.Logger
	Sekarang func() time.Time
}

type barisNota struct {
	ID          string `json:"id"`
	WeddingID   string `json:"wedding_id"`
	PathGambar  string `json:"path_gambar"`
	StatusProse string `json:"status_proses"`
}

func (p *Pemroses) sekarang() time.Time {
	if p.Sekarang != nil {
		return p.Sekarang()
	}
	return time.Now()
}

func (p *Pemroses) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

func filterID(id string, status string) url.Values {
	f := url.Values{"id": {"eq." + id}}
	if status != "" {
		f.Set("status_proses", "eq."+status)
	}
	return f
}

// Proses menjalankan seluruh alur untuk satu nota. Galat dikembalikan hanya untuk gangguan
// infrastruktur (database atau Storage tidak terjangkau). Dalam kasus itu nota sudah
// dikembalikan ke status menunggu, jadi aman dicoba lagi.
func (p *Pemroses) Proses(ctx context.Context, id string) (Hasil, error) {
	if p.LLM == nil {
		return Hasil{}, ErrTidakAdaPenyedia
	}

	// Klaim atomik: hanya satu pemanggil yang berhasil mengubah menunggu menjadi diproses.
	// Pemicu ganda (Next.js dan penyapu) tidak akan memproses nota yang sama dua kali.
	var diklaim []barisNota
	ctxDB, batal := context.WithTimeout(ctx, waktuDB)
	err := p.DB.Perbarui(ctxDB, "receipts", filterID(id, "menunggu"),
		map[string]any{"status_proses": "diproses", "pesan_galat": nil}, &diklaim)
	batal()
	if err != nil {
		return Hasil{}, fmt.Errorf("gagal mengklaim nota: %w", err)
	}
	if len(diklaim) == 0 {
		return p.periksaTidakDiklaim(ctx, id)
	}

	r := diklaim[0]
	hasil, err := p.prosesDiklaim(ctx, r)
	if err != nil {
		p.kembalikanKeMenunggu(r.ID)
		return Hasil{}, err
	}
	return hasil, nil
}

// periksaTidakDiklaim membedakan nota yang tidak ada dari nota yang sudah diproses.
func (p *Pemroses) periksaTidakDiklaim(ctx context.Context, id string) (Hasil, error) {
	var ada []barisNota
	ctxDB, batal := context.WithTimeout(ctx, waktuDB)
	defer batal()
	if err := p.DB.Pilih(ctxDB, "receipts", url.Values{"id": {"eq." + id}, "select": {"id"}}, &ada); err != nil {
		return Hasil{}, fmt.Errorf("gagal memeriksa nota: %w", err)
	}
	if len(ada) == 0 {
		return Hasil{Status: StatusTidakDitemukan}, nil
	}
	return Hasil{Status: StatusSudahDiproses}, nil
}

func (p *Pemroses) prosesDiklaim(ctx context.Context, r barisNota) (Hasil, error) {
	log := p.log().With("nota", r.ID)

	// Path harus berada di folder pernikahan pemilik nota. Tanpa pemeriksaan ini, path yang
	// diubah menjadi milik pernikahan lain akan membuat worker (yang memakai kunci yang
	// melewati RLS) membaca, lalu bisa menghapus, berkas orang lain.
	if !polaPath.MatchString(r.PathGambar) || !strings.HasPrefix(r.PathGambar, strings.ToLower(r.WeddingID)+"/") {
		log.Warn("path nota tidak sesuai pernikahan, ditolak")
		return p.tandaiGagal(ctx, r, pesanBerkasTakSah)
	}

	ctxDB, batal := context.WithTimeout(ctx, waktuDB*2)
	isi, _, err := p.DB.UnduhObjek(ctxDB, BucketNota, r.PathGambar, BatasUkuranBerkas)
	batal()
	if err != nil {
		var galat *supabase.GalatAPI
		switch {
		case errors.Is(err, supabase.ErrObjekTerlaluBesar):
			return p.tandaiGagal(ctx, r, pesanTerlaluBesar)
		case errors.As(err, &galat) && galat.TidakDitemukan():
			return p.tandaiGagal(ctx, r, pesanBerkasHilang)
		}
		return Hasil{}, fmt.Errorf("gagal mengunduh berkas: %w", err)
	}

	// Jenis berkas ditentukan dari isinya. Ekstensi di path dan tipe dari klien bisa dipalsukan.
	mime, ok := llm.DeteksiMIME(isi)
	if !ok {
		return p.tandaiGagal(ctx, r, pesanFormat)
	}

	permintaan := llm.Permintaan{
		Instruksi: Instruksi,
		Berkas:    &llm.Berkas{MIME: mime, Isi: isi},
		NamaSkema: NamaSkema,
		Skema:     Skema,
		Validasi: func(raw []byte) error {
			_, err := UraiHasil(raw)
			return err
		},
	}
	ctxLLM, batalLLM := context.WithTimeout(ctx, BatasWaktuLLM)
	jawaban, err := p.LLM.Hasilkan(ctxLLM, permintaan)
	batalLLM()
	if err != nil {
		return p.tanganiGalatLLM(ctx, r, err)
	}

	hm, err := UraiHasil(jawaban.JSON)
	if err != nil {
		// Seharusnya tidak terjadi karena sudah divalidasi di rantai
		return p.tandaiGagal(ctx, r, pesanTidakTerbaca)
	}
	penyedia := jawaban.Penyedia + "/" + jawaban.Model

	if !hm.AdalahNota {
		h, err := p.hapusBukanNota(ctx, r, hm)
		h.Penyedia = penyedia
		return h, err
	}
	h, err := p.buatDraf(ctx, r, hm, jawaban)
	h.Penyedia = penyedia
	return h, err
}

// tanganiGalatLLM menerjemahkan kegagalan rantai: ditunda bila sifatnya sementara,
// gagal bila semua penyedia yang dicoba menolak isi berkas.
func (p *Pemroses) tanganiGalatLLM(ctx context.Context, r barisNota, err error) (Hasil, error) {
	var gr *llm.GalatRantai
	switch {
	case errors.As(err, &gr) && gr.Putusan() == llm.PutusanGagal:
		p.log().Info("semua penyedia menolak nota", "nota", r.ID, "rincian", err.Error())
		return p.tandaiGagal(ctx, r, pesanTidakTerbaca)
	case errors.As(err, &gr), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		p.log().Info("pemrosesan ditunda", "nota", r.ID, "rincian", err.Error())
		p.kembalikanKeMenunggu(r.ID)
		return Hasil{Status: StatusDitunda}, nil
	}
	return Hasil{}, fmt.Errorf("galat tak terduga dari rantai AI: %w", err)
}

// buatDraf membuat pengeluaran berstatus draf lalu menautkannya ke nota. Draf tidak ikut
// hitungan budget dan laporan sampai pengguna mengonfirmasinya.
func (p *Pemroses) buatDraf(ctx context.Context, r barisNota, hm *HasilModel, jawaban *llm.Hasil) (Hasil, error) {
	tanggal, dariNota := PilihTanggal(hm.Tanggal, p.sekarang())
	deskripsi := hm.NamaToko
	if deskripsi == "" {
		deskripsi = "Nota belanja"
	}

	var dibuat []struct {
		ID string `json:"id"`
	}
	ctxDB, batal := context.WithTimeout(ctx, waktuDB)
	err := p.DB.Sisipkan(ctxDB, "expenses", map[string]any{
		"wedding_id":   r.WeddingID,
		"deskripsi":    deskripsi,
		"nominal":      hm.TotalRupiah,
		"tanggal":      tanggal,
		"sumber":       "ekstraksi_ai",
		"status_entri": "draf",
	}, &dibuat)
	batal()
	if err != nil {
		var galat *supabase.GalatAPI
		if errors.As(err, &galat) && galat.Status >= 400 && galat.Status < 500 {
			// Ditolak database karena isinya, mengulang tidak akan membantu
			p.log().Error("database menolak draf pengeluaran", "nota", r.ID, "status", galat.Status, "kode", galat.Kode)
			return p.tandaiGagal(ctx, r, pesanGagalSimpan)
		}
		return Hasil{}, fmt.Errorf("gagal menyimpan draf: %w", err)
	}
	if len(dibuat) != 1 || dibuat[0].ID == "" {
		return Hasil{}, errors.New("database tidak mengembalikan id draf")
	}
	idDraf := dibuat[0].ID

	// Yang disimpan di hasil_ekstraksi adalah hasil yang sudah dibersihkan, bukan jawaban
	// mentah model
	ringkasan := map[string]any{
		"adalah_nota":        true,
		"nama_toko":          hm.NamaToko,
		"tanggal_terbaca":    hm.Tanggal,
		"tanggal_dipakai":    tanggal,
		"tanggal_dari_nota":  dariNota,
		"total_rupiah":       hm.TotalRupiah,
		"kategori_perkiraan": hm.Kategori,
		"penyedia":           jawaban.Penyedia,
		"model":              jawaban.Model,
	}
	var diperbarui []barisNota
	ctxDB, batal = context.WithTimeout(ctx, waktuDB)
	err = p.DB.Perbarui(ctxDB, "receipts", filterID(r.ID, "diproses"), map[string]any{
		"status_proses":   "selesai",
		"expense_id":      idDraf,
		"hasil_ekstraksi": ringkasan,
		"pesan_galat":     nil,
	}, &diperbarui)
	batal()
	if err != nil || len(diperbarui) == 0 {
		// Draf tanpa tautan akan menggantung dan terhitung ganda saat nota diproses ulang
		p.hapusDrafYatim(idDraf)
		if err != nil {
			return Hasil{}, fmt.Errorf("gagal menautkan draf ke nota: %w", err)
		}
		p.log().Warn("klaim nota hilang sebelum selesai, draf dibatalkan", "nota", r.ID)
		return Hasil{Status: StatusSudahDiproses}, nil
	}
	p.log().Info("draf pengeluaran dibuat", "nota", r.ID)
	return Hasil{Status: StatusSelesai}, nil
}

func (p *Pemroses) hapusDrafYatim(idDraf string) {
	ctx, batal := context.WithTimeout(context.Background(), waktuPemulihan)
	defer batal()
	if err := p.DB.Hapus(ctx, "expenses", url.Values{"id": {"eq." + idDraf}}); err != nil {
		p.log().Error("draf pengeluaran yatim gagal dihapus", "draf", idDraf, "galat", err.Error())
	}
}

// hapusBukanNota menghapus berkas lalu baris nota, dan terakhir membuat pemberitahuan.
// Urutannya disengaja: berkas dulu karena itu data pengguna yang tidak boleh tertinggal
// yatim di Storage, dan pemberitahuan terakhir karena kegagalannya paling ringan
// (pengguna hanya tidak tahu alasannya).
func (p *Pemroses) hapusBukanNota(ctx context.Context, r barisNota, hm *HasilModel) (Hasil, error) {
	ctxDB, batal := context.WithTimeout(ctx, waktuDB)
	err := p.DB.HapusObjek(ctxDB, BucketNota, r.PathGambar)
	batal()
	if err != nil {
		p.log().Error("berkas bukan-nota gagal dihapus", "nota", r.ID, "galat", err.Error())
		return p.tandaiGagal(ctx, r, pesanGagalHapus)
	}

	ctxDB, batal = context.WithTimeout(ctx, waktuDB)
	err = p.DB.Hapus(ctxDB, "receipts", filterID(r.ID, "diproses"))
	batal()
	if err != nil {
		p.log().Error("baris bukan-nota gagal dihapus", "nota", r.ID, "galat", err.Error())
		return p.tandaiGagal(ctx, r, pesanGagalHapus)
	}

	ctxDB, batal = context.WithTimeout(ctx, waktuDB)
	err = p.DB.Sisipkan(ctxDB, "pemberitahuan_nota", map[string]any{
		"wedding_id": r.WeddingID,
		"pesan":      pesanBukanNota(hm.Alasan),
	}, nil)
	batal()
	if err != nil {
		// Berkas dan baris sudah terhapus. Pengguna hanya kehilangan penjelasannya.
		p.log().Error("pemberitahuan bukan-nota gagal dibuat", "nota", r.ID, "galat", err.Error())
	}
	p.log().Info("berkas bukan nota dihapus", "nota", r.ID)
	return Hasil{Status: StatusBukanNota}, nil
}

// pesanBukanNota menyusun pemberitahuan maksimal 300 karakter (batas kolom). Alasan dari
// model sudah dibersihkan, tetapi tetap hanya dipakai sebagai keterangan tambahan.
func pesanBukanNota(alasan string) string {
	pesan := pesanBukanNotaAwal
	if alasan != "" {
		pesan += " Alasan: " + alasan
	}
	if r := []rune(pesan); len(r) > 300 {
		pesan = string(r[:300])
	}
	return pesan
}

// tandaiGagal menutup nota dengan status gagal dan pesan untuk pengguna. Hanya berlaku
// bila nota masih berstatus diproses, supaya tidak menimpa keadaan yang sudah berubah.
func (p *Pemroses) tandaiGagal(ctx context.Context, r barisNota, pesan string) (Hasil, error) {
	var diperbarui []barisNota
	ctxDB, batal := context.WithTimeout(ctx, waktuDB)
	defer batal()
	err := p.DB.Perbarui(ctxDB, "receipts", filterID(r.ID, "diproses"),
		map[string]any{"status_proses": "gagal", "pesan_galat": pesan}, &diperbarui)
	if err != nil {
		return Hasil{}, fmt.Errorf("gagal menandai nota gagal: %w", err)
	}
	if len(diperbarui) == 0 {
		return Hasil{Status: StatusSudahDiproses}, nil
	}
	return Hasil{Status: StatusGagal}, nil
}

// kembalikanKeMenunggu memakai konteks sendiri karena konteks pemrosesan bisa saja sudah
// habis, padahal pemulihan inilah yang mencegah nota tertinggal selamanya berstatus diproses.
func (p *Pemroses) kembalikanKeMenunggu(id string) {
	ctx, batal := context.WithTimeout(context.Background(), waktuPemulihan)
	defer batal()
	var hasil []barisNota
	err := p.DB.Perbarui(ctx, "receipts", filterID(id, "diproses"), map[string]any{"status_proses": "menunggu"}, &hasil)
	if err != nil {
		// Nota tertinggal diproses. Penyapu terjadwal (Tugas 7) akan mengembalikannya.
		p.log().Error("nota gagal dikembalikan ke menunggu", "nota", id, "galat", err.Error())
	}
}
