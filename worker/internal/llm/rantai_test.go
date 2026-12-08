package llm

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// palsu adalah penyedia tiruan yang perilakunya diatur per uji
type palsu struct {
	nama, model string
	mampu       func(mime string, ukuran int) bool
	balas       func(ctx context.Context) (*Hasil, error)
	dipanggil   atomic.Int32
}

func (p *palsu) Nama() string  { return p.nama }
func (p *palsu) Model() string { return p.model }
func (p *palsu) Mampu(mime string, ukuran int) bool {
	if p.mampu == nil {
		return true
	}
	return p.mampu(mime, ukuran)
}
func (p *palsu) Hasilkan(ctx context.Context, _ Permintaan) (*Hasil, error) {
	p.dipanggil.Add(1)
	return p.balas(ctx)
}

func berhasil(nama string) func(context.Context) (*Hasil, error) {
	return func(context.Context) (*Hasil, error) {
		return &Hasil{JSON: []byte(`{"dari":"` + nama + `"}`), Penyedia: nama}, nil
	}
}

func gagal(jenis Jenis, tunggu time.Duration, harian bool) func(context.Context) (*Hasil, error) {
	return func(context.Context) (*Hasil, error) {
		return nil, &Galat{Penyedia: "x", Model: "y", Jenis: jenis, Tunggu: tunggu, HarianHabis: harian}
	}
}

func baru(nama string, balas func(context.Context) (*Hasil, error)) *palsu {
	return &palsu{nama: nama, model: "m", balas: balas}
}

// jam adalah jam palsu yang bisa dimajukan
type jam struct {
	mu sync.Mutex
	t  time.Time
}

func (j *jam) sekarang() time.Time  { j.mu.Lock(); defer j.mu.Unlock(); return j.t }
func (j *jam) maju(d time.Duration) { j.mu.Lock(); j.t = j.t.Add(d); j.mu.Unlock() }
func jamBaru() *jam                 { return &jam{t: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)} }

func rantaiUji(t *testing.T, j *jam, batas map[string]int, p ...Penyedia) *Rantai {
	t.Helper()
	r, err := BaruRantai(p, OpsiRantai{Sekarang: j.sekarang, BatasHarian: batas})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func dari(t *testing.T, h *Hasil, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("seharusnya berhasil: %v", err)
	}
	return h.Penyedia
}

func TestBaruRantaiValidasi(t *testing.T) {
	if _, err := BaruRantai(nil, OpsiRantai{}); err == nil {
		t.Error("rantai kosong harus ditolak")
	}
	if _, err := BaruRantai([]Penyedia{nil}, OpsiRantai{}); err == nil {
		t.Error("penyedia nil harus ditolak")
	}
	a, b := baru("g", berhasil("a")), baru("g", berhasil("b"))
	if _, err := BaruRantai([]Penyedia{a, b}, OpsiRantai{}); err == nil {
		t.Error("kunci penyedia ganda harus ditolak")
	}
}

func TestPenyediaPertamaBerhasilTidakMemanggilYangLain(t *testing.T) {
	a, b := baru("a", berhasil("a")), baru("b", berhasil("b"))
	r := rantaiUji(t, jamBaru(), nil, a, b)
	h, err := r.Hasilkan(context.Background(), permintaanUji())
	if dari(t, h, err) != "a" || b.dipanggil.Load() != 0 {
		t.Errorf("hanya penyedia pertama yang boleh dipanggil, b dipanggil %d kali", b.dipanggil.Load())
	}
	if got := strings.Join(r.Kunci(), ","); got != "a/m,b/m" {
		t.Errorf("urutan rantai salah: %s", got)
	}
}

func TestPindahKePenyediaBerikutnyaSaatBatasTercapai(t *testing.T) {
	a, b := baru("a", gagal(JenisBatas, 0, false)), baru("b", berhasil("b"))
	h, err := rantaiUji(t, jamBaru(), nil, a, b).Hasilkan(context.Background(), permintaanUji())
	if dari(t, h, err) != "b" || a.dipanggil.Load() != 1 {
		t.Errorf("harus pindah ke b setelah a kena batas")
	}
}

func TestSirkuitMengistirahatkanPenyediaSesuaiRetryAfter(t *testing.T) {
	j := jamBaru()
	a, b := baru("a", gagal(JenisBatas, 45*time.Second, false)), baru("b", berhasil("b"))
	r := rantaiUji(t, j, nil, a, b)

	harusBerhasil(t, r)
	if a.dipanggil.Load() != 1 {
		t.Fatalf("a harus dicoba sekali, dicoba %d", a.dipanggil.Load())
	}

	// Selama istirahat, a tidak disentuh lagi
	j.maju(44 * time.Second)
	harusBerhasil(t, r)
	if a.dipanggil.Load() != 1 {
		t.Errorf("a masih istirahat dan tidak boleh dipanggil, dipanggil %d kali", a.dipanggil.Load())
	}

	// Setelah lewat 45 detik, a dicoba lagi
	j.maju(2 * time.Second)
	harusBerhasil(t, r)
	if a.dipanggil.Load() != 2 {
		t.Errorf("a harus dicoba lagi setelah istirahat selesai, dipanggil %d kali", a.dipanggil.Load())
	}
}

func harusBerhasil(t *testing.T, r *Rantai) string {
	t.Helper()
	h, err := r.Hasilkan(context.Background(), permintaanUji())
	return dari(t, h, err)
}

func TestIstirahatNaikBertahapTanpaRetryAfterDanResetSetelahBerhasil(t *testing.T) {
	j := jamBaru()
	var gagalDulu atomic.Bool
	gagalDulu.Store(true)
	a := baru("a", func(ctx context.Context) (*Hasil, error) {
		if gagalDulu.Load() {
			return nil, &Galat{Jenis: JenisBatas}
		}
		return &Hasil{JSON: []byte(`{}`), Penyedia: "a"}, nil
	})
	b := baru("b", berhasil("b"))
	r := rantaiUji(t, j, nil, a, b)
	jalan := func() { _, _ = r.Hasilkan(context.Background(), permintaanUji()) }

	jalan() // 429 pertama: istirahat 30 detik
	j.maju(31 * time.Second)
	jalan() // 429 kedua: istirahat 1 menit
	j.maju(31 * time.Second)
	before := a.dipanggil.Load()
	jalan() // masih istirahat 1 menit, tidak boleh dipanggil
	if a.dipanggil.Load() != before {
		t.Error("istirahat kedua harus lebih panjang dari yang pertama (30 detik lalu 1 menit)")
	}

	j.maju(40 * time.Second)
	gagalDulu.Store(false)
	h, err := r.Hasilkan(context.Background(), permintaanUji())
	if dari(t, h, err) != "a" {
		t.Fatal("a harus berhasil setelah istirahat selesai")
	}
	// Setelah berhasil, tingkat istirahat kembali ke awal
	e := r.entri[0]
	if e.tingkat != 0 || !e.bukaSampai.IsZero() {
		t.Errorf("keberhasilan harus mereset sirkuit: tingkat=%d bukaSampai=%v", e.tingkat, e.bukaSampai)
	}
}

func TestKuotaHarianHabisIstirahatPanjang(t *testing.T) {
	j := jamBaru()
	a, b := baru("a", gagal(JenisBatas, 5*time.Second, true)), baru("b", berhasil("b"))
	r := rantaiUji(t, j, nil, a, b)
	_, _ = r.Hasilkan(context.Background(), permintaanUji())
	j.maju(10 * time.Minute)
	_, _ = r.Hasilkan(context.Background(), permintaanUji())
	if a.dipanggil.Load() != 1 {
		t.Errorf("kuota harian habis harus diistirahatkan minimal 30 menit walau Retry-After pendek, a dipanggil %d kali", a.dipanggil.Load())
	}
}

func TestGangguanSementaraMembukaSirkuitSetelahTigaKaliBeruntun(t *testing.T) {
	j := jamBaru()
	a, b := baru("a", gagal(JenisSementara, 0, false)), baru("b", berhasil("b"))
	r := rantaiUji(t, j, nil, a, b)
	for i := 0; i < 3; i++ {
		_, _ = r.Hasilkan(context.Background(), permintaanUji())
	}
	if a.dipanggil.Load() != 3 {
		t.Fatalf("tiga permintaan pertama masih mencoba a, dicoba %d", a.dipanggil.Load())
	}
	_, _ = r.Hasilkan(context.Background(), permintaanUji())
	if a.dipanggil.Load() != 3 {
		t.Errorf("setelah tiga gagal beruntun a harus diistirahatkan, dicoba %d", a.dipanggil.Load())
	}
}

func TestKonfigurasiBermasalahDiistirahatkanLamaDanDicatatSebagaiError(t *testing.T) {
	j := jamBaru()
	var log bytes.Buffer
	a, b := baru("a", gagal(JenisKonfigurasi, 0, false)), baru("b", berhasil("b"))
	r, _ := BaruRantai([]Penyedia{a, b}, OpsiRantai{Sekarang: j.sekarang, Log: slog.New(slog.NewTextHandler(&log, nil))})
	_, _ = r.Hasilkan(context.Background(), permintaanUji())
	j.maju(9 * time.Minute)
	_, _ = r.Hasilkan(context.Background(), permintaanUji())
	if a.dipanggil.Load() != 1 {
		t.Error("kunci atau model yang salah tidak akan sembuh sendiri, jadi harus diistirahatkan 10 menit")
	}
	if !strings.Contains(log.String(), "level=ERROR") {
		t.Errorf("masalah konfigurasi harus dicatat sebagai ERROR: %s", log.String())
	}
}

func TestPermintaanDitolakTidakMengistirahatkanPenyedia(t *testing.T) {
	a, b := baru("a", gagal(JenisDitolak, 0, false)), baru("b", berhasil("b"))
	r := rantaiUji(t, jamBaru(), nil, a, b)
	for i := 0; i < 3; i++ {
		h, err := r.Hasilkan(context.Background(), permintaanUji())
		if dari(t, h, err) != "b" {
			t.Fatal("harus pindah ke b")
		}
	}
	if a.dipanggil.Load() != 3 {
		t.Errorf("penolakan karena isi berkas bukan salah penyedia, jadi a tetap dicoba tiap kali: %d", a.dipanggil.Load())
	}
}

func TestPenandaKemampuanMelewatiPenyediaYangTidakMampu(t *testing.T) {
	soloGambar := func(mime string, _ int) bool { return mime != MIMEPDF }
	a := &palsu{nama: "a", model: "m", balas: berhasil("a"), mampu: soloGambar}
	b := baru("b", berhasil("b"))
	r := rantaiUji(t, jamBaru(), nil, a, b)

	p := permintaanUji()
	p.Berkas = &Berkas{MIME: MIMEPDF, Isi: []byte("%PDF-1.4")}
	h, err := r.Hasilkan(context.Background(), p)
	if dari(t, h, err) != "b" || a.dipanggil.Load() != 0 {
		t.Errorf("a tidak mampu PDF dan tidak boleh dipanggil: dipanggil %d kali", a.dipanggil.Load())
	}
}

func TestPutusanTundaBilaTidakAdaYangMampuAtauYangMampuIstirahat(t *testing.T) {
	soloGambar := func(mime string, _ int) bool { return mime != MIMEPDF }
	// Tidak ada yang mampu membaca PDF
	r := rantaiUji(t, jamBaru(), nil,
		&palsu{nama: "a", model: "m", balas: berhasil("a"), mampu: soloGambar},
		&palsu{nama: "b", model: "m", balas: berhasil("b"), mampu: soloGambar})
	p := permintaanUji()
	p.Berkas = &Berkas{MIME: MIMEPDF, Isi: []byte("%PDF-1.4")}
	_, err := r.Hasilkan(context.Background(), p)
	var gr *GalatRantai
	if !errors.As(err, &gr) || gr.Putusan() != PutusanTunda {
		t.Fatalf("tanpa penyedia yang mampu, nota harus ditunda, bukan digagalkan: %v", err)
	}

	// Satu-satunya yang mampu sedang kena batas
	g := &palsu{nama: "g", model: "m", balas: gagal(JenisBatas, 0, false)}
	r2 := rantaiUji(t, jamBaru(), nil, g, &palsu{nama: "b", model: "m", balas: berhasil("b"), mampu: soloGambar})
	_, err = r2.Hasilkan(context.Background(), p)
	if !errors.As(err, &gr) || gr.Putusan() != PutusanTunda {
		t.Fatalf("penyedia mampu yang kena batas berarti tunda: %v", err)
	}
}

func TestPutusanGagalHanyaBilaSemuaYangDicobaMenolakIsiBerkas(t *testing.T) {
	r := rantaiUji(t, jamBaru(), nil,
		baru("a", gagal(JenisDitolak, 0, false)),
		baru("b", gagal(JenisKeluaranBuruk, 0, false)))
	_, err := r.Hasilkan(context.Background(), permintaanUji())
	var gr *GalatRantai
	if !errors.As(err, &gr) || gr.Putusan() != PutusanGagal {
		t.Fatalf("semua menolak isi berkas berarti gagal: %v", err)
	}
	if !strings.Contains(err.Error(), "a/m gagal (permintaan ditolak)") || !strings.Contains(err.Error(), "b/m gagal (keluaran tidak utuh)") {
		t.Errorf("pesan harus merinci tiap penyedia: %v", err)
	}

	// Satu menolak, satu lagi kena batas: belum bisa disimpulkan gagal
	r2 := rantaiUji(t, jamBaru(), nil,
		baru("a", gagal(JenisDitolak, 0, false)),
		baru("b", gagal(JenisBatas, 0, false)))
	_, err = r2.Hasilkan(context.Background(), permintaanUji())
	if !errors.As(err, &gr) || gr.Putusan() != PutusanTunda {
		t.Fatalf("campuran penolakan dan batas harus ditunda: %v", err)
	}

	// Satu menolak, satu lagi sedang istirahat dari permintaan sebelumnya: tetap tunda
	j := jamBaru()
	b := baru("b", gagal(JenisBatas, time.Minute, false))
	r3 := rantaiUji(t, j, nil, baru("a", gagal(JenisDitolak, 0, false)), b)
	_, _ = r3.Hasilkan(context.Background(), permintaanUji())
	_, err = r3.Hasilkan(context.Background(), permintaanUji())
	if !errors.As(err, &gr) || gr.Putusan() != PutusanTunda {
		t.Fatalf("penyedia yang istirahat berarti tunda: %v", err)
	}
}

func TestJatahHarianLokal(t *testing.T) {
	j := jamBaru()
	a, b := baru("a", berhasil("a")), baru("b", berhasil("b"))
	r := rantaiUji(t, j, map[string]int{"a/m": 2}, a, b)
	var dariA, dariB int
	for i := 0; i < 5; i++ {
		h, err := r.Hasilkan(context.Background(), permintaanUji())
		if dari(t, h, err) == "a" {
			dariA++
		} else {
			dariB++
		}
	}
	if dariA != 2 || dariB != 3 {
		t.Errorf("jatah 2 per hari: a melayani %d, b melayani %d", dariA, dariB)
	}
	// Hari baru (UTC), jatah kembali penuh
	j.maju(24 * time.Hour)
	h, err := r.Hasilkan(context.Background(), permintaanUji())
	if dari(t, h, err) != "a" {
		t.Error("jatah harus kembali pulih di hari berikutnya")
	}
}

func TestJatahLokalDikembalikanBilaPenyediaMenjawab429(t *testing.T) {
	j := jamBaru()
	a := baru("a", gagal(JenisBatas, time.Second, false))
	b := baru("b", berhasil("b"))
	r := rantaiUji(t, j, map[string]int{"a/m": 2}, a, b)
	for i := 0; i < 3; i++ {
		_, _ = r.Hasilkan(context.Background(), permintaanUji())
		j.maju(2 * time.Second)
	}
	// 429 tidak memakai kuota penyedia, jadi jatah lokal tidak boleh habis oleh 429
	if a.dipanggil.Load() != 3 {
		t.Errorf("a harus tetap dicoba karena jatah dikembalikan setelah 429, dicoba %d kali", a.dipanggil.Load())
	}
}

func TestPembatalanKonteksMenghentikanRantaiTanpaPindah(t *testing.T) {
	batalkan := func(batal context.CancelFunc) func(context.Context) (*Hasil, error) {
		return func(c context.Context) (*Hasil, error) {
			batal()
			return nil, c.Err()
		}
	}

	// Dibatalkan di penyedia tengah: penyedia berikutnya tidak boleh dipanggil
	ctx, batal := context.WithCancel(context.Background())
	a, b := baru("a", batalkan(batal)), baru("b", berhasil("b"))
	r := rantaiUji(t, jamBaru(), nil, a, b)
	_, err := r.Hasilkan(ctx, permintaanUji())
	if !errors.Is(err, context.Canceled) || b.dipanggil.Load() != 0 {
		t.Errorf("pembatalan harus menghentikan rantai: galat %v, b dipanggil %d", err, b.dipanggil.Load())
	}

	// Dibatalkan di penyedia TERAKHIR: hasilnya tetap context.Canceled, bukan GalatRantai
	// yang menyiratkan semua penyedia gagal
	ctx2, batal2 := context.WithCancel(context.Background())
	tunggal := baru("a", batalkan(batal2))
	r2 := rantaiUji(t, jamBaru(), nil, tunggal)
	_, err = r2.Hasilkan(ctx2, permintaanUji())
	var gr *GalatRantai
	if !errors.Is(err, context.Canceled) || errors.As(err, &gr) {
		t.Errorf("pembatalan di penyedia terakhir harus berupa context.Canceled, dapat %v", err)
	}

	// Pembatalan bukan salah penyedia: hitungan gagal beruntun dan sirkuitnya tidak boleh berubah
	for nama, rr := range map[string]*Rantai{"tengah": r, "terakhir": r2} {
		if e := rr.entri[0]; e.gagalBeruntun != 0 || !e.bukaSampai.IsZero() {
			t.Errorf("rantai %s: pembatalan tidak boleh dihitung sebagai kegagalan penyedia (gagalBeruntun=%d)", nama, e.gagalBeruntun)
		}
	}
}

func TestWaktuTersisaTerlaluPendekMelewatiPenyedia(t *testing.T) {
	a := baru("a", berhasil("a"))
	r, _ := BaruRantai([]Penyedia{a}, OpsiRantai{WaktuSisaMin: 5 * time.Second})
	ctx, batal := context.WithTimeout(context.Background(), time.Second)
	defer batal()
	_, err := r.Hasilkan(ctx, permintaanUji())
	var gr *GalatRantai
	if !errors.As(err, &gr) || a.dipanggil.Load() != 0 || gr.Putusan() != PutusanTunda {
		t.Errorf("sisa waktu 1 detik < 5 detik: penyedia dilewati dan ditunda, dapat %v", err)
	}
}

func TestGalatTakTerdugaDiperlakukanSebagaiGangguanSementara(t *testing.T) {
	a := baru("a", func(context.Context) (*Hasil, error) { return nil, errors.New("panic kecil") })
	b := baru("b", berhasil("b"))
	h, err := rantaiUji(t, jamBaru(), nil, a, b).Hasilkan(context.Background(), permintaanUji())
	if dari(t, h, err) != "b" {
		t.Error("galat tak terduga harus tetap membuat rantai pindah")
	}
}

func TestPermintaanTidakSahDitolakSebelumMemanggilPenyedia(t *testing.T) {
	a := baru("a", berhasil("a"))
	p := permintaanUji()
	p.Skema = nil
	if _, err := rantaiUji(t, jamBaru(), nil, a).Hasilkan(context.Background(), p); err == nil || a.dipanggil.Load() != 0 {
		t.Errorf("permintaan tanpa skema harus ditolak lebih dulu: %v", err)
	}
}

func TestRantaiAmanDipakaiBersamaan(t *testing.T) {
	a := baru("a", gagal(JenisBatas, time.Second, false))
	b := baru("b", berhasil("b"))
	c := baru("c", gagal(JenisSementara, 0, false))
	r := rantaiUji(t, jamBaru(), map[string]int{"b/m": 1000}, a, c, b)

	var wg sync.WaitGroup
	var sukses atomic.Int32
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.Hasilkan(context.Background(), permintaanUji()); err == nil {
				sukses.Add(1)
			}
		}()
	}
	wg.Wait()
	if sukses.Load() != 50 {
		t.Errorf("semua permintaan harus berakhir di b, berhasil %d dari 50", sukses.Load())
	}
}

func TestKonteksSudahBatalSebelumMulaiTidakMemanggilPenyedia(t *testing.T) {
	ctx, batal := context.WithCancel(context.Background())
	batal()
	a, b := baru("a", berhasil("a")), baru("b", berhasil("b"))
	_, err := rantaiUji(t, jamBaru(), nil, a, b).Hasilkan(ctx, permintaanUji())
	if !errors.Is(err, context.Canceled) || a.dipanggil.Load() != 0 || b.dipanggil.Load() != 0 {
		t.Errorf("konteks yang sudah batal tidak boleh memanggil penyedia mana pun: galat %v, a=%d b=%d",
			err, a.dipanggil.Load(), b.dipanggil.Load())
	}
}

// menggantung adalah penyedia yang tidak menjawab sampai konteksnya habis, seperti
// penyedia yang tertahan di timeout klien
func menggantung(c context.Context) (*Hasil, error) {
	<-c.Done()
	return nil, c.Err()
}

func TestPenyediaMenggantungTidakMenghabiskanSeluruhBatasWaktu(t *testing.T) {
	a, b := baru("a", menggantung), baru("b", berhasil("b"))
	var log bytes.Buffer
	r, err := BaruRantai([]Penyedia{a, b}, OpsiRantai{WaktuSisaMin: 10 * time.Millisecond, Log: slog.New(slog.NewTextHandler(&log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, batal := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer batal()

	mulai := time.Now()
	h, err := r.Hasilkan(ctx, permintaanUji())
	if dari(t, h, err) != "b" {
		t.Fatal("penyedia cadangan harus sempat menjawab")
	}
	if d := time.Since(mulai); d > 450*time.Millisecond {
		t.Errorf("a hanya boleh memakai separuh sisa waktu (sekitar 300 ms), total %v", d)
	}
	if !strings.Contains(log.String(), "melewati jatah waktu percobaan") {
		t.Errorf("log harus menyebut penyebab yang jelas: %s", log.String())
	}
	// Habis jatah waktu dihitung sebagai gangguan sementara penyedia, bukan pembatalan dari pemanggil
	if e := r.entri[0]; e.gagalBeruntun != 1 {
		t.Errorf("jatah waktu yang habis harus dihitung sebagai gangguan sementara: gagalBeruntun=%d", e.gagalBeruntun)
	}
}

func TestPenyediaTerakhirBolehMemakaiSeluruhSisaWaktu(t *testing.T) {
	lambat := baru("a", func(c context.Context) (*Hasil, error) {
		select {
		case <-time.After(420 * time.Millisecond):
			return &Hasil{JSON: []byte(`{}`), Penyedia: "a"}, nil
		case <-c.Done():
			return nil, c.Err()
		}
	})
	r, _ := BaruRantai([]Penyedia{lambat}, OpsiRantai{WaktuSisaMin: 10 * time.Millisecond})
	ctx, batal := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer batal()
	// Penyedia tunggal butuh 420 ms dari sisa 600 ms. Bila waktunya dipotong jadi separuh (300 ms), ia gagal
	h, err := r.Hasilkan(ctx, permintaanUji())
	if dari(t, h, err) != "a" {
		t.Error("penyedia terakhir harus boleh memakai seluruh sisa waktu")
	}
}

func TestBatasWaktuIndukHabisTetapDikembalikanSebagaiGalatKonteks(t *testing.T) {
	r, _ := BaruRantai([]Penyedia{baru("a", menggantung)}, OpsiRantai{WaktuSisaMin: 10 * time.Millisecond})
	ctx, batal := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer batal()
	_, err := r.Hasilkan(ctx, permintaanUji())
	var gr *GalatRantai
	if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, &gr) {
		t.Errorf("batas waktu induk yang habis harus dikembalikan sebagai DeadlineExceeded, dapat %v", err)
	}
}

func TestValidasiMenolakJawabanLaluRantaiPindahKePenyediaBerikutnya(t *testing.T) {
	var log bytes.Buffer
	a, b := baru("a", berhasil("a")), baru("b", berhasil("b"))
	r, _ := BaruRantai([]Penyedia{a, b}, OpsiRantai{Log: slog.New(slog.NewTextHandler(&log, nil))})
	p := permintaanUji()
	var diperiksa []string
	p.Validasi = func(isi []byte) error {
		diperiksa = append(diperiksa, string(isi))
		if strings.Contains(string(isi), `"a"`) {
			return errors.New("total tidak valid")
		}
		return nil
	}
	h, err := r.Hasilkan(context.Background(), p)
	if dari(t, h, err) != "b" || a.dipanggil.Load() != 1 || len(diperiksa) != 2 {
		t.Errorf("jawaban a ditolak validasi, b harus menjawab: diperiksa %v", diperiksa)
	}
	if !strings.Contains(log.String(), "jawaban ditolak validasi: total tidak valid") {
		t.Errorf("alasan penolakan harus tercatat di log: %s", log.String())
	}
	// Penolakan validasi bukan salah penyedia: sirkuit a tetap tertutup
	if e := r.entri[0]; !e.bukaSampai.IsZero() || e.gagalBeruntun != 0 {
		t.Error("penolakan validasi tidak boleh mengistirahatkan penyedia")
	}
}

func TestSemuaJawabanDitolakValidasiBerartiPutusanGagal(t *testing.T) {
	r := rantaiUji(t, jamBaru(), nil, baru("a", berhasil("a")), baru("b", berhasil("b")))
	p := permintaanUji()
	p.Validasi = func([]byte) error { return errors.New("tidak lolos") }
	_, err := r.Hasilkan(context.Background(), p)
	var gr *GalatRantai
	if !errors.As(err, &gr) || gr.Putusan() != PutusanGagal {
		t.Fatalf("semua jawaban ditolak validasi harus berputusan gagal: %v", err)
	}
	if !strings.Contains(err.Error(), "keluaran tidak utuh") {
		t.Errorf("pesan harus menyebut jenis keluaran buruk: %v", err)
	}
}

func TestValidasiTidakDipanggilBilaPenyediaGagal(t *testing.T) {
	r := rantaiUji(t, jamBaru(), nil, baru("a", gagal(JenisBatas, 0, false)), baru("b", berhasil("b")))
	p := permintaanUji()
	var n int
	p.Validasi = func([]byte) error { n++; return nil }
	if h, err := r.Hasilkan(context.Background(), p); dari(t, h, err) != "b" || n != 1 {
		t.Errorf("validasi hanya untuk jawaban yang benar-benar ada: dipanggil %d kali", n)
	}
}
