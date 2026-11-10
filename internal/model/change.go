package model

import "slices"

// Campos automáticos (R5): os únicos que o observado grava no NetBox sem
// revisão humana. Todo o resto vira pendência.
const (
	FieldSerial     = "serial"
	FieldFirmware   = "firmware"
	FieldLastSeen   = "last_seen"
	FieldLibreNMSID = "librenms_id"
	FieldNetdiscoIP = "netdisco_ip"
)

// AutomaticFields é a lista fechada da R5.
var AutomaticFields = []string{FieldSerial, FieldFirmware, FieldLastSeen, FieldLibreNMSID, FieldNetdiscoIP}

// IsAutomatic informa se o campo pode ser gravado sem revisão (R5).
func IsAutomatic(field string) bool { return slices.Contains(AutomaticFields, field) }

// Change é uma mudança automática num objeto do NetBox.
type Change struct {
	Kind     string `json:"kind"`      // device
	ObjectID int    `json:"object_id"` // id no NetBox
	Object   string `json:"object"`    // nome, para log e relatório
	Field    string `json:"field"`
	From     string `json:"from"`
	To       string `json:"to"`
	Origin   Origin `json:"origin,omitempty"` // fonte do valor novo
}

// SkippedChange é uma mudança automática que não pôde ser gravada, com o
// motivo (ex.: campo sem destino no NetBox). Não bloqueia as demais.
type SkippedChange struct {
	Change Change `json:"change"`
	Reason string `json:"reason"`
}

// ApplyResult diz o que uma gravação fez: em dry-run, só Planned (R2).
type ApplyResult struct {
	Mode    Mode            `json:"mode"`
	Planned []Change        `json:"planned,omitempty"`
	Applied []Change        `json:"applied,omitempty"`
	Skipped []SkippedChange `json:"skipped,omitempty"`
}
