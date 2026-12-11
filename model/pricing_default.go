package model

import (
	"strings"
)

type defaultVendorRule struct {
	pattern    string
	vendorName string
	modelIcon  string
}

// 有序的默认供应商与模型图标匹配规则（长前缀/具体规则优先，避免 map 随机遍历歧义）
var defaultVendorRules = []defaultVendorRule{
	{pattern: "nano-banana", vendorName: "Google", modelIcon: "NanoBanana.Color"},
	{pattern: "nanobanana", vendorName: "Google", modelIcon: "NanoBanana.Color"},
	{pattern: "minimax", vendorName: "MiniMax"},
	{pattern: "abab", vendorName: "MiniMax"},
	{pattern: "hailuo", vendorName: "MiniMax"},
	{pattern: "mimo-", vendorName: "小米"},
	{pattern: "mimo_", vendorName: "小米"},
	{pattern: "xiaomi", vendorName: "小米"},
	{pattern: "seedream", vendorName: "字节跳动"},
	{pattern: "seedance", vendorName: "字节跳动"},
	{pattern: "sd-2.", vendorName: "字节跳动"},
	{pattern: "doubao", vendorName: "字节跳动"},
	{pattern: "suno", vendorName: "Suno"},
	{pattern: "chirp-", vendorName: "Suno"},
	{pattern: "jimeng", vendorName: "即梦"},
	{pattern: "kling", vendorName: "快手"},
	{pattern: "vidu", vendorName: "Vidu"},
	{pattern: "deepseek", vendorName: "DeepSeek"},
	{pattern: "claude", vendorName: "Anthropic"},
	{pattern: "gemini", vendorName: "Google"},
	{pattern: "gemma", vendorName: "Google"},
	{pattern: "learnlm", vendorName: "Google"},
	{pattern: "moonshot", vendorName: "Moonshot"},
	{pattern: "kimi", vendorName: "Moonshot"},
	{pattern: "chatglm", vendorName: "智谱"},
	{pattern: "glm-", vendorName: "智谱"},
	{pattern: "cogview", vendorName: "智谱"},
	{pattern: "cogvideo", vendorName: "智谱"},
	{pattern: "qwen", vendorName: "阿里巴巴"},
	{pattern: "qwq-", vendorName: "阿里巴巴"},
	{pattern: "grok", vendorName: "xAI"},
	{pattern: "dall-e", vendorName: "OpenAI"},
	{pattern: "whisper", vendorName: "OpenAI"},
	{pattern: "chatgpt", vendorName: "OpenAI"},
	{pattern: "text-embedding", vendorName: "OpenAI"},
	{pattern: "gpt", vendorName: "OpenAI"},
	{pattern: "o1", vendorName: "OpenAI"},
	{pattern: "o3", vendorName: "OpenAI"},
	{pattern: "o4-", vendorName: "OpenAI"},
	{pattern: "ernie", vendorName: "百度"},
	{pattern: "spark", vendorName: "讯飞"},
	{pattern: "hunyuan", vendorName: "腾讯"},
	{pattern: "baichuan", vendorName: "百川"},
	{pattern: "step-", vendorName: "阶跃星辰"},
	{pattern: "internlm", vendorName: "书生浦语"},
	{pattern: "command", vendorName: "Cohere"},
	{pattern: "@cf/", vendorName: "Cloudflare"},
	{pattern: "360", vendorName: "360"},
	{pattern: "01-ai", vendorName: "零一万物"},
	{pattern: "yi-", vendorName: "零一万物"},
	{pattern: "jina", vendorName: "Jina"},
	{pattern: "mistral", vendorName: "Mistral"},
	{pattern: "mixtral", vendorName: "Mistral"},
	{pattern: "llama", vendorName: "Meta"},
	{pattern: "midjourney", vendorName: "Midjourney"},
	{pattern: "mj_", vendorName: "Midjourney"},
	{pattern: "flux", vendorName: "Flux"},
}

// 供应商默认图标映射
var defaultVendorIcons = map[string]string{
	"OpenAI":     "OpenAI",
	"Anthropic":  "Claude.Color",
	"Google":     "Gemini.Color",
	"Moonshot":   "Moonshot",
	"智谱":         "Zhipu.Color",
	"阿里巴巴":       "Qwen.Color",
	"DeepSeek":   "DeepSeek.Color",
	"MiniMax":    "Minimax.Color",
	"小米":         "XiaomiMiMo",
	"Xiaomi":     "XiaomiMiMo",
	"MiMo":       "XiaomiMiMo",
	"Suno":       "Suno",
	"百度":         "Wenxin.Color",
	"讯飞":         "Spark.Color",
	"腾讯":         "Hunyuan.Color",
	"百川":         "Baichuan.Color",
	"阶跃星辰":       "Stepfun.Color",
	"书生浦语":       "InternLM.Color",
	"Cohere":     "Cohere.Color",
	"Cloudflare": "Cloudflare.Color",
	"360":        "Ai360.Color",
	"零一万物":       "Yi.Color",
	"Jina":       "Jina",
	"Mistral":    "Mistral.Color",
	"xAI":        "XAI",
	"Meta":       "Ollama",
	"字节跳动":       "Doubao.Color",
	"快手":         "Kling.Color",
	"即梦":         "Jimeng.Color",
	"Vidu":       "Vidu",
	"Midjourney": "Midjourney",
	"Flux":       "Flux",
	"微软":         "AzureAI",
	"Microsoft":  "AzureAI",
	"Azure":      "AzureAI",
}

func matchDefaultVendorRule(modelName string) (defaultVendorRule, bool) {
	modelLower := strings.ToLower(strings.TrimSpace(modelName))
	if modelLower == "" {
		return defaultVendorRule{}, false
	}
	for _, rule := range defaultVendorRules {
		if strings.Contains(modelLower, rule.pattern) {
			return rule, true
		}
	}
	return defaultVendorRule{}, false
}

// initDefaultVendorMapping 为未配置供应商或图标的模型补充默认供应商与模型专属图标
func initDefaultVendorMapping(metaMap map[string]*Model, vendorMap map[int]*Vendor, enableAbilities []AbilityWithChannel) {
	for _, ability := range enableAbilities {
		modelName := ability.Model
		existing, exists := metaMap[modelName]
		if exists {
			if existing.Status != 1 {
				continue
			}
			needVendor := existing.VendorID == 0
			needIcon := strings.TrimSpace(existing.Icon) == ""
			if !needVendor && !needIcon {
				continue
			}
			rule, matched := matchDefaultVendorRule(modelName)
			if !matched {
				continue
			}
			if !needVendor && rule.modelIcon == "" {
				continue
			}
			cloned := *existing
			if needVendor {
				cloned.VendorID = getOrCreateVendor(rule.vendorName, vendorMap)
			}
			if needIcon && rule.modelIcon != "" {
				cloned.Icon = rule.modelIcon
			}
			metaMap[modelName] = &cloned
			continue
		}

		vendorID := 0
		modelIcon := ""
		if rule, matched := matchDefaultVendorRule(modelName); matched {
			vendorID = getOrCreateVendor(rule.vendorName, vendorMap)
			modelIcon = rule.modelIcon
		}

		metaMap[modelName] = &Model{
			ModelName: modelName,
			Icon:      modelIcon,
			VendorID:  vendorID,
			Status:    1,
			NameRule:  NameRuleExact,
		}
	}
}

// 查找或创建供应商
func getOrCreateVendor(vendorName string, vendorMap map[int]*Vendor) int {
	for id, vendor := range vendorMap {
		if vendor.Name == vendorName {
			return id
		}
	}

	newVendor := &Vendor{
		Name:   vendorName,
		Status: 1,
		Icon:   getDefaultVendorIcon(vendorName),
	}

	if err := newVendor.Insert(); err != nil {
		return 0
	}

	vendorMap[newVendor.Id] = newVendor
	return newVendor.Id
}

// 获取供应商默认图标
func getDefaultVendorIcon(vendorName string) string {
	if icon, exists := defaultVendorIcons[vendorName]; exists {
		return icon
	}
	return ""
}
