package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingDefaultVendorAndIconMapping(t *testing.T) {
	resetPricingEndpointTestTables(t)

	insertPricingEndpointChannel(t, 1, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	modelsToInsert := []string{
		"MiniMax-M4",
		"[nv]minimax-m3.1-flash",
		"mimo-v2.6-pro",
		"nano-banana-2",
		"seedream-5.0",
		"sd-2.0-03",
		"suno_music",
	}
	for _, m := range modelsToInsert {
		insertPricingEndpointAbility(t, 1, m)
	}

	// Simulate an existing DB Model row with description configured but VendorID/Icon left unset.
	require.NoError(t, DB.Create(&Model{
		ModelName:   "mimo-v2.6-pro",
		Description: "Xiaomi MiMo flagship",
		Status:      1,
		NameRule:    NameRuleExact,
	}).Error)

	InitChannelCache()
	pricings := GetPricing()
	vendors := GetVendors()

	vendorByID := make(map[int]PricingVendor, len(vendors))
	for _, v := range vendors {
		vendorByID[v.ID] = v
	}

	pricingByModel := make(map[string]Pricing, len(pricings))
	for _, p := range pricings {
		pricingByModel[p.ModelName] = p
	}

	tests := []struct {
		modelName      string
		wantVendorName string
		wantVendorIcon string
		wantModelIcon  string
		wantDesc       string
	}{
		{
			modelName:      "MiniMax-M4",
			wantVendorName: "MiniMax",
			wantVendorIcon: "Minimax.Color",
		},
		{
			modelName:      "[nv]minimax-m3.1-flash",
			wantVendorName: "MiniMax",
			wantVendorIcon: "Minimax.Color",
		},
		{
			modelName:      "mimo-v2.6-pro",
			wantVendorName: "小米",
			wantVendorIcon: "XiaomiMiMo",
			wantDesc:       "Xiaomi MiMo flagship",
		},
		{
			modelName:      "nano-banana-2",
			wantVendorName: "Google",
			wantVendorIcon: "Gemini.Color",
			wantModelIcon:  "NanoBanana.Color",
		},
		{
			modelName:      "seedream-5.0",
			wantVendorName: "字节跳动",
			wantVendorIcon: "Doubao.Color",
		},
		{
			modelName:      "sd-2.0-03",
			wantVendorName: "字节跳动",
			wantVendorIcon: "Doubao.Color",
		},
		{
			modelName:      "suno_music",
			wantVendorName: "Suno",
			wantVendorIcon: "Suno",
		},
	}

	for _, tc := range tests {
		t.Run(tc.modelName, func(t *testing.T) {
			p, ok := pricingByModel[tc.modelName]
			require.True(t, ok, "missing pricing entry for %s", tc.modelName)
			require.NotZero(t, p.VendorID, "expected non-zero vendor_id for %s", tc.modelName)

			v, ok := vendorByID[p.VendorID]
			require.True(t, ok, "missing vendor %d for %s", p.VendorID, tc.modelName)
			assert.Equal(t, tc.wantVendorName, v.Name)
			assert.Equal(t, tc.wantVendorIcon, v.Icon)
			assert.Equal(t, tc.wantModelIcon, p.Icon)
			if tc.wantDesc != "" {
				assert.Equal(t, tc.wantDesc, p.Description)
			}
		})
	}
}
