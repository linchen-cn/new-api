package billing_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoPriceLoadAndLookup(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{"Doubao-Seedance-2.6":{"mode":"per_second","prices":{"480p":0.01,"480p_video":0.02,"4k":0.1,"4k_video":0.2}}}`,
	}))

	setting, ok := GetVideoPrice("Doubao-Seedance-2.6")
	require.True(t, ok)
	require.Equal(t, VideoBillingModePerSecond, setting.Mode)

	tests := []struct {
		name       string
		resolution string
		withVideo  bool
		wantPrice  float64
		wantOK     bool
	}{
		{name: "text only 480p", resolution: "480p", withVideo: false, wantPrice: 0.01, wantOK: true},
		{name: "video input 480p", resolution: "480p", withVideo: true, wantPrice: 0.02, wantOK: true},
		{name: "uppercase resolution", resolution: "4K", withVideo: true, wantPrice: 0.2, wantOK: true},
		{name: "2160p normalizes to 4k", resolution: "2160P", withVideo: false, wantPrice: 0.1, wantOK: true},
		{name: "unconfigured tier", resolution: "1080p", withVideo: false, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			price, found := setting.Price(tt.resolution, tt.withVideo)
			assert.Equal(t, tt.wantOK, found)
			if tt.wantOK {
				assert.Equal(t, tt.wantPrice, price)
			}
		})
	}

	_, ok = GetVideoPrice("unconfigured-model")
	assert.False(t, ok)
}

func TestHasVideoPriceRequiresPositivePrice(t *testing.T) {
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_price": `{` +
			`"priced-model":{"mode":"per_second","prices":{"720p":0.02}},` +
			`"empty-prices-model":{"mode":"per_second","prices":{}},` +
			`"zero-price-model":{"mode":"per_token","prices":{"720p":0}}` +
			`}`,
	}))

	assert.True(t, HasVideoPrice("priced-model"))
	assert.False(t, HasVideoPrice("empty-prices-model"))
	assert.False(t, HasVideoPrice("zero-price-model"))
	assert.False(t, HasVideoPrice("unconfigured-model"))
}
