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

## Struktur

| Folder | Isi |
|---|---|
| `cmd/worker` | Titik masuk: memuat konfigurasi, menyalakan server, berhenti rapi saat SIGTERM |
| `internal/konfigurasi` | Pembacaan dan validasi environment, pembungkus `Rahasia` agar kunci tidak bocor ke log |
| `internal/server` | Rute, otorisasi token, batas ukuran body, pencatatan, pemulihan panic |
| `internal/supabase` | Klien REST dan Storage Supabase |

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
