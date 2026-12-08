# Worker Wedding Tracker

Layanan Go yang memproses nota belanja lewat AI vision dan memeriksa reminder terjadwal.
Dipanggil dari Next.js dan dari cron eksternal. Hanya memakai standard library Go.

## Menjalankan di lokal

```bash
cd worker
cp .env.example .env      # lalu isi nilainya
go run ./cmd/worker
```

Cek kesehatan tanpa token, lalu cek bahwa endpoint lain menolak permintaan tanpa token:

```bash
curl -i http://localhost:8080/healthz
curl -i -X POST http://localhost:8080/worker/check-reminders
curl -i -X POST -H "Authorization: Bearer $WORKER_TOKEN" http://localhost:8080/worker/check-reminders
```

Permintaan kedua menjawab 401, permintaan ketiga menjawab 501 sampai handler-nya dibuat.

## Menjalankan pengujian

```bash
cd worker
go vet ./...
go test -race -count=1 -cover ./...
```

## Memeriksa kunci penyedia AI

Sebelum nota dikirim lewat aplikasi, periksa dulu bahwa tiap kunci dan model benar-benar
jalan, memakai satu berkas nota milik sendiri. Berkas itu dikirim ke penyedia AI sungguhan.

```bash
cd worker
go run ./cmd/llmcek -berkas ~/nota-uji.jpg -tiap-penyedia
```

Tanpa `-tiap-penyedia`, perintah menjalankan rantai seperti yang dilakukan worker dan
menampilkan penyedia mana yang akhirnya menjawab.

## Struktur

| Folder | Isi |
|---|---|
| `cmd/worker` | Titik masuk: memuat konfigurasi, menyalakan server, berhenti rapi saat SIGTERM |
| `internal/konfigurasi` | Pembacaan dan validasi environment, pembungkus `Rahasia` agar kunci tidak bocor ke log |
| `internal/server` | Rute, otorisasi token, batas ukuran body, pencatatan, pemulihan panic |
| `internal/supabase` | Klien REST dan Storage Supabase |
| `internal/nota` | Pemrosesan satu nota: klaim, unduh, ekstraksi, validasi, draf pengeluaran |
| `internal/llm` | Antarmuka penyedia AI, adaptor Gemini, Groq, OpenRouter, dan rantai dengan perpindahan otomatis |
| `cmd/llmcek` | Alat bantu lokal untuk memeriksa kunci penyedia AI, tidak ikut di-deploy |

## Keputusan desain

- Otorisasi memakai token Bearer yang dibandingkan lewat hash dengan waktu konstan.
- Token wajib heksadesimal minimal 64 karakter, sehingga kunci API penyedia lain tidak
  bisa tertukar masuk ke sini.
- Kunci Supabase bertipe `sb_secret_...` hanya dikirim lewat header `apikey`. Mengirimnya
  juga sebagai Bearer membuat gateway Supabase menolaknya sebagai JWT tidak valid.
- Klien Supabase tidak mengikuti redirect, memvalidasi path Storage, dan membatasi ukuran
  jawaban supaya kunci tidak bisa bocor ke alamat lain atau memori habis oleh berkas raksasa.
- Pengecekan reminder tidak memakai goroutine penjadwal, karena instance gratis di Render
  tidur saat sepi. Pemicunya cron eksternal yang sekaligus membangunkan layanan.

## Rantai penyedia AI

Pembacaan nota memakai beberapa penyedia berurutan: dua model Gemini, lalu Groq, lalu
OpenRouter. Pemilihannya kode biasa yang deterministik, bukan agen AI, karena aturan
"model ini untuk tugas itu, pindah ke yang lain bila kena batas" tidak butuh penalaran.
Menyerahkannya ke LLM menambah biaya token, latensi, dan permukaan serangan lewat isi foto
yang tidak dipercaya.

- **Penanda kemampuan.** Tiap penyedia melaporkan jenis dan ukuran berkas yang bisa
  dibacanya. Hanya Gemini yang membaca PDF dan HEIC, jadi berkas seperti itu otomatis
  melewati penyedia lain.
- **Pemutus sirkuit.** Penyedia yang menjawab 429 diistirahatkan sesuai `Retry-After` atau
  `retryDelay`, atau naik bertahap dari 30 detik sampai 1 jam bila tidak ada petunjuk.
  Kuota harian yang habis diistirahatkan minimal 30 menit. Kunci atau model yang salah
  diistirahatkan 10 menit dan dicatat sebagai galat.
- **Jatah harian lokal.** Opsional lewat `LLM_BATAS_HARIAN`, untuk menghemat panggilan yang
  pasti ditolak. Hitungannya di memori dan hilang saat worker restart, sehingga sumber
  kebenaran kuota tetap jawaban 429 dari penyedia.
- **Putusan.** Bila semua gagal, rantai menyarankan menunda (sementara) atau menggagalkan
  (semua penyedia yang dicoba menolak isi berkas). Pemanggil yang memutuskan.
- Kuota gratis dihitung per model, bukan per layanan. Karena itu dua model Gemini
  didaftarkan sebagai dua penyedia terpisah, masing-masing dengan sirkuit sendiri.
- Daftar model berubah cepat (Gemini mengganti generasi tiap beberapa bulan), jadi semua
  nama model bisa diganti lewat environment tanpa menyentuh kode.

## Alur pemrosesan nota

`POST /worker/process-receipt` menerima `{"receipt_id": "<uuid>"}`. Hanya id yang diterima.
Pernikahan dan path berkas selalu dibaca worker sendiri dari database.

1. **Klaim atomik.** `UPDATE ... WHERE status_proses = 'menunggu'` mengubahnya menjadi
   `diproses`. Pemicu ganda (Next.js dan penyapu) tidak bisa memproses nota yang sama dua kali.
2. **Pemeriksaan path.** Harus berbentuk `<id pernikahan>/<id berkas>.<ekstensi>` dan berawalan id
   pernikahan pemilik nota. Worker memakai kunci yang melewati RLS, jadi path tidak boleh dipercaya.
3. **Unduh dan kenali jenis berkas dari isinya**, bukan dari ekstensi atau tipe dari klien.
4. **Ekstraksi lewat rantai penyedia AI**, dengan validasi per penyedia. Jawaban yang ditolak
   validasi membuat rantai pindah ke penyedia lain, jadi "percobaan ulang" berarti model berbeda.
5. **Validasi ketat.** Keluaran model adalah masukan tidak tepercaya. `adalah_nota` wajib boolean,
   total wajib angka bulat lebih dari 0 dan kurang dari 10 miliar, dan jawaban "bukan nota" yang
   masih memuat nama toko dan total ditolak sebagai tidak konsisten. Menghapus nota yang keliru
   dinyatakan bukan nota berarti data pengguna hilang, jadi keraguan diselesaikan dengan bertanya
   ke penyedia lain, bukan dengan menghapus.
6. **Hasil:**

| Keadaan | Tindakan | Respons |
|---|---|---|
| Nota sah | Draf pengeluaran dibuat (`status_entri = draf`, tanpa kategori dan vendor), nota `selesai` | `selesai` |
| Bukan nota | Berkas dihapus, baris dihapus, pemberitahuan dibuat | `bukan_nota` |
| Semua penyedia menolak isi berkas | Nota `gagal` dengan pesan ramah, berkas dipertahankan | `gagal` |
| Kuota habis, gangguan, tidak ada penyedia yang mampu | Kembali ke `menunggu` | `ditunda` |
| Nota sudah diproses | Tidak ada | `sudah_diproses` |

Tanggal draf memakai tanggal dari nota bila masuk akal (2015 sampai besok), selain itu tanggal hari
ini menurut WIB. Nilai asli dari model tetap disimpan di `hasil_ekstraksi`.

Pemrosesan tidak dibatalkan saat pemanggil memutus koneksi. Next.js berhenti menunggu setelah 50
detik, tetapi nota yang sudah diklaim harus selesai agar tidak tertinggal berstatus `diproses`.
Log hanya memuat id nota dan hasilnya, tidak pernah nama toko, nominal, atau alasan dari model.
