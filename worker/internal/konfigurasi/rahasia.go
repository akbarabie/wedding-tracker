package konfigurasi

import "log/slog"

// Rahasia membungkus nilai sensitif seperti token dan kunci API. Semua cara mencetaknya
// (fmt, slog, JSON) menghasilkan teks penutup, sehingga rahasia tidak ikut bocor ke log
// walaupun struct konfigurasi tidak sengaja dicetak utuh. Nilai aslinya hanya bisa
// diambil lewat Nilai(), jadi setiap tempat yang memakainya mudah dicari.
type Rahasia string

const teksTutup = "[disembunyikan]"

// String dipakai fmt untuk verb %s dan %v
func (Rahasia) String() string { return teksTutup }

// GoString dipakai fmt untuk verb %#v
func (Rahasia) GoString() string { return `"` + teksTutup + `"` }

// LogValue dipakai slog saat nilai dicatat sebagai atribut
func (Rahasia) LogValue() slog.Value { return slog.StringValue(teksTutup) }

// MarshalText dipakai encoding/json dan paket lain yang mengenali TextMarshaler
func (Rahasia) MarshalText() ([]byte, error) { return []byte(teksTutup), nil }

// Nilai mengembalikan isi asli. Panggil hanya di titik yang memang butuh rahasianya,
// misalnya saat membuat header Authorization.
func (r Rahasia) Nilai() string { return string(r) }
