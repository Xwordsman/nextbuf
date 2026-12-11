package ads

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"testing"
	"time"

	"golang.org/x/image/bmp"
)

func TestFeedUploadImageFormats(t *testing.T) {
	for _, test := range []struct {
		name, mediaType string
		width, height   int
		encode          func(io.Writer, image.Image) error
		wantErr         error
	}{
		{"PNG", "image/png", 64, 64, png.Encode, nil},
		{"JPEG", "image/jpeg", 64, 64, func(w io.Writer, m image.Image) error { return jpeg.Encode(w, m, nil) }, nil},
		{"GIF", "image/gif", 64, 64, func(w io.Writer, m image.Image) error { return gif.Encode(w, m, nil) }, nil},
		{"BMP", "", 64, 64, bmp.Encode, ErrImageFormat},
		{"narrow PNG", "image/png", 24, 160, png.Encode, nil},
		{"wide PNG", "image/png", 2560, 1080, png.Encode, nil},
		{"pixel limit", "", 4000, 2001, png.Encode, ErrFeedImagePixels},
	} {
		t.Run(test.name, func(t *testing.T) {
			var data bytes.Buffer
			if err := test.encode(&data, image.NewGray(image.Rect(0, 0, test.width, test.height))); err != nil {
				t.Fatal(err)
			}
			creative := Creative{
				Title: "Feed campaign", Destination: "https://example.org",
				FeedTitles: []string{"Feed headline"}, FeedImages: []ImageUpload{{Data: data.Bytes()}},
			}
			err := creative.Validate("feed")
			if !errors.Is(err, test.wantErr) || creative.FeedImages[0].Type != test.mediaType {
				t.Fatalf("got media type %q and error %v, want %q and %v", creative.FeedImages[0].Type, err, test.mediaType, test.wantErr)
			}
		})
	}
}

func TestPartialSettingsKeepDefaults(t *testing.T) {
	var settings Settings
	if err := json.Unmarshal([]byte(`{"enabled":true,"home_feed":false,"text_limit":0}`), &settings); err != nil {
		t.Fatal(err)
	}
	want := Defaults()
	want.Enabled, want.HomeFeed, want.TextLimit = true, false, 0
	if settings != want {
		t.Fatalf("partial settings = %+v, want %+v", settings, want)
	}
	if !settings.ShowFeedDescription || settings.DirectLinks {
		t.Fatal("legacy settings must show feed descriptions and use redirects")
	}
}

func TestPresentationSettingsRoundTrip(t *testing.T) {
	settings := Defaults()
	settings.ShowFeedDescription, settings.DirectLinks = false, true
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var saved Settings
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved != settings {
		t.Fatalf("saved settings = %+v, want %+v", saved, settings)
	}
}

func TestCalendarPricing(t *testing.T) {
	var settings Settings
	if err := json.Unmarshal([]byte(`{"enabled":true,"partner_price":0,"banner_price":10}`), &settings); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		kind   string
		months int
		cents  int64
	}{
		{"partner", 12, 28800}, {"banner", 1, 30000}, {"banner", 3, 90000}, {"banner", 6, 180000},
		{"banner", 12, 324000}, {"text", 12, 108000}, {"feed", 12, 540000},
	} {
		quote, ok := settings.Quote(check.kind, check.months)
		if !ok || quote.Price != check.cents {
			t.Errorf("%s for %d months = %+v, want %d cents", check.kind, check.months, quote, check.cents)
		}
	}
	if _, ok := settings.Quote("partner", 1); ok {
		t.Error("partner accepted a monthly term")
	}
	settings.TextPrice, settings.QuarterDiscount = 1, 500
	if quote, _ := settings.Quote("text", 3); quote.Price != 2 {
		t.Errorf("half-cent quote did not round up: %+v", quote)
	}
}

func TestQuotesIncludePaymentMode(t *testing.T) {
	settings := Defaults()
	settings.TextPrice, settings.TextPoints = 123, 123
	cash, _ := settings.Quote("text", 1)
	settings.PaymentMode = PayPoints
	coins, _ := settings.Quote("text", 1)
	if cash.FormValue() == coins.FormValue() || cash.Amount("金币") != "1.23 元" || coins.Amount("金币") != "123 金币" {
		t.Fatalf("payment modes produced unexpected quotes: %+v, %+v", cash, coins)
	}
	year, _ := settings.Quote("text", 12)
	if year.Price != 1328 || settings.Catalog(false, false, "金币").Text.Unavailable == "" {
		t.Fatalf("unexpected yearly quote or catalog availability: %+v", year)
	}
}

func TestCalendarEndDate(t *testing.T) {
	for _, check := range []struct {
		start, end string
		months     int
	}{
		{"2027-01-31T10:30:00+08:00", "2027-02-28T10:30:00+08:00", 1},
		{"2028-02-29T10:30:00+08:00", "2029-02-28T10:30:00+08:00", 12},
		{"2027-11-30T10:30:00+08:00", "2028-02-29T10:30:00+08:00", 3},
	} {
		start, err := time.Parse(time.RFC3339, check.start)
		if err != nil {
			t.Fatal(err)
		}
		if got := endDate(start, check.months).Format(time.RFC3339); got != check.end {
			t.Errorf("from %s for %d months = %s, want %s", check.start, check.months, got, check.end)
		}
	}
}
