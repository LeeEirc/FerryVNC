package desktop

import "github.com/nsgo-dev/nsgo/core"

// Keep the system's UI face for controls. Explicit Han fallbacks keep Chinese
// labels consistent with the interface language on other system locales.
const (
	uiFamily   = "system-ui, PingFang SC, Microsoft YaHei UI, Noto Sans CJK SC"
	nameFamily = "AvenirNext-Medium, Segoe UI Variable Display, PingFangSC-Regular, " + uiFamily
	monoFamily = "Menlo, Consolas, monospace"
)

// Apply additional tracking only to short action labels. Editable fields,
// device names and body text keep the font's natural spacing.
var (
	windowStyle    = grow.Merge(core.Style{Language: "zh-Hans", FontFamily: uiFamily})
	pageType       = core.Style{FontSize: 24, FontWeight: core.FontWeightMedium}
	panelType      = core.Style{FontSize: 17, FontWeight: core.FontWeightMedium}
	sectionType    = core.Style{FontSize: 14, FontWeight: core.FontWeightMedium}
	actionType     = core.Style{FontSize: 13, FontWeight: core.FontWeightNormal, LetterSpacing: 0.2}
	fieldLabelType = core.Style{FontSize: 12, FontWeight: core.FontWeightNormal}
	hintType       = core.Style{FontSize: 12, LineHeightMultiple: 1.5}
	addressType    = core.Style{FontFamily: "Avenir Next, Segoe UI Variable Text, " + uiFamily, FontSize: 12.5, FontVariant: core.FontTabularNums}
	metricType     = core.Style{FontSize: 12, FontVariant: core.FontTabularNums}
)

// The display name can itself be a host and port. Use the same metrics
// for both so a device keeps its place when the user gives it a name.
func deviceNameType(size core.Points) core.Style {
	return core.Style{FontFamily: nameFamily, FontSize: size, FontVariant: core.FontTabularNums}
}
