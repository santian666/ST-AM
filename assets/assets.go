package assets

import (
	_ "embed"
	"encoding/json"
)

//go:embed logo.svg
var LogoSVG []byte

//go:embed icon.png
var IconPNG []byte

//go:embed tray.png
var TrayPNG []byte

type VersionMeta struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

func ParseVersion(raw []byte) VersionMeta {
	var m VersionMeta
	if err := json.Unmarshal(raw, &m); err != nil || m.Version == "" {
		return VersionMeta{Name: "ST多账号管理", Version: "0.0.1", Description: "Muse 多账号独立环境管理器"}
	}
	if m.Name == "" {
		m.Name = "ST多账号管理"
	}
	return m
}
