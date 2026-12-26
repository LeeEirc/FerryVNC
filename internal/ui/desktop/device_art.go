package desktop

import (
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
)

// These covers never use the remote framebuffer. NSGo shares the drawing of
// each parsed, text-free SVG between cards of the same size.
func deviceArt(index int, height core.Points) core.Node {
	i := index % len(deviceCovers)
	if i < 0 {
		i += len(deviceCovers)
	}
	return core.SVGView{
		SVG: deviceCovers[i](),
		Style: core.Style{Width: core.Pct(100), Height: core.Pt(height),
			FlexShrink: core.NoShrink, PointerEvents: core.PointerEventsNone},
	}
}

var deviceCovers = [...]func() *core.SVG{
	deviceCover(foldArt, false, "#c2efff", "#7498f5", "#55caff", "#0969fb", "#2726be", "#07186d"),
	deviceCover(waveArt, false, "#dcfff8", "#72bdd7", "#5cf1dd", "#00adb7", "#08608d", "#04356b"),
	deviceCover(lakeArt, false, "#ffc18b", "#fa817f", "#ffb45a", "#ea6154", "#a23164", "#3f235f"),
	deviceCover(lakeArt, true, "#cff9ff", "#628fea", "#84d8e7", "#528dc7", "#285998", "#092f57"),
	deviceCover(foldArt, true, "#f8eaff", "#ad8aef", "#d7baff", "#9b65ff", "#6430c6", "#301485"),
	deviceCover(waveArt, true, "#e4f0ff", "#7184ed", "#7ad5f9", "#4b70d8", "#3347a9", "#1b226c"),
}

func deviceCover(art string, mirror bool, sky, haze, light, mid, shade, ink string) func() *core.SVG {
	return sync.OnceValue(func() *core.SVG {
		art = `<rect width="360" height="145" fill="url(#sky)"/>` + art
		if mirror {
			art = `<g transform="translate(360 0) scale(-1 1)">` + art + `</g>`
		}
		colors := strings.NewReplacer("@sky", sky, "@haze", haze, "@light", light, "@mid", mid, "@shade", shade, "@ink", ink)
		return core.MustParseSVG([]byte(colors.Replace(coverSky + art + "</svg>")))
	})
}

const coverSky = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 360 145" preserveAspectRatio="xMidYMid slice">
<defs>
  <linearGradient id="sky" x2=".92" y2=".36">
    <stop stop-color="@sky"/><stop offset="1" stop-color="@haze"/>
  </linearGradient>
  <linearGradient id="glass" x2=".76" y2=".52">
    <stop stop-color="@sky"/><stop offset=".38" stop-color="@light"/><stop offset=".79" stop-color="@mid"/><stop offset="1" stop-color="@shade"/>
  </linearGradient>
  <linearGradient id="silk" x1=".73" x2=".28" y2="1">
    <stop stop-color="@light"/><stop offset=".45" stop-color="@mid"/><stop offset="1" stop-color="@ink"/>
  </linearGradient>
  <linearGradient id="deep" x1=".1" y1=".2" x2=".91" y2=".74">
    <stop stop-color="@mid"/><stop offset=".46" stop-color="@shade"/><stop offset="1" stop-color="@ink"/>
  </linearGradient>
  <linearGradient id="edge">
    <stop stop-color="@sky" stop-opacity=".08"/><stop offset=".55" stop-color="#fff" stop-opacity=".9"/><stop offset="1" stop-color="@sky" stop-opacity=".12"/>
  </linearGradient>
  <radialGradient id="gleam">
    <stop stop-color="@sky" stop-opacity=".64"/><stop offset="1" stop-color="@light" stop-opacity="0"/>
  </radialGradient>
</defs>`

const foldArt = `
<ellipse cx="103" cy="62" rx="138" ry="94" fill="url(#gleam)"/>
<path fill="url(#glass)" stroke="url(#edge)" stroke-width=".8" d="M-8 128C93 117 90 3 177 7C235 10 263 122 368 -15V154H-8Z"/>
<path fill="url(#deep)" d="M12 154C105 134 127 3 183 8C224 14 221 98 314 62L368 58V154Z"/>
<path fill="url(#silk)" d="M48 154C151 121 137 8 184 8C138 12 184 158 368 22V154Z"/>
<path fill="url(#glass)" stroke="url(#edge)" stroke-width=".8" d="M11 154C155 144 111 70 235 59C311 52 309 5 368 -9V154Z"/>
<path fill="url(#deep)" d="M70 154C168 133 137 48 236 60C303 69 325 40 368 -2V154Z"/>
<path fill="url(#silk)" d="M83 154C184 145 132 54 228 59C171 69 235 108 321 154Z"/>
<ellipse cx="200" cy="64" rx="55" ry="35" fill="url(#gleam)" opacity=".49"/>
<path fill="url(#glass)" stroke="url(#edge)" stroke-width=".8" d="M135 154C266 128 257 11 368 17C309 24 353 115 248 154Z"/>
<path fill="url(#deep)" d="M179 154C299 141 282 64 368 43V154Z"/>
`

const waveArt = `
<path fill="url(#silk)" d="M-8 96C92 89 115 -6 203 11C260 22 290 94 368 22V154H-8Z"/>
<path fill="url(#deep)" d="M-8 121C73 98 132 13 177 10C130 29 211 160 368 42V154H-8Z"/>
<path fill="url(#glass)" stroke="url(#edge)" stroke-width=".8" d="M-8 139C56 140 102 51 177 48C239 45 304 64 368 -9V154H-8Z"/>
<path fill="url(#silk)" d="M-8 151C82 145 103 83 197 73C280 64 309 64 368 12V154H-8Z"/>
<ellipse cx="117" cy="77" rx="114" ry="58" fill="url(#gleam)" opacity=".76"/>
<path fill="url(#deep)" stroke="url(#edge)" stroke-width=".8" d="M-8 67C74 78 176 173 368 42V154H-8Z"/>
<path fill="url(#glass)" d="M-8 86C93 92 127 191 368 75V154H-8Z"/>
<path fill="url(#silk)" stroke="url(#edge)" stroke-width=".8" d="M112 154C241 148 286 48 368 57V154Z"/>
<path fill="url(#deep)" d="M221 154C300 120 306 74 368 60V154Z"/>
`

const lakeArt = `
<defs>
  <radialGradient id="glow">
    <stop stop-color="#fffad9"/><stop offset="1" stop-color="@sky" stop-opacity="0"/>
  </radialGradient>
  <linearGradient id="mist" x2=".11" y2=".78">
    <stop stop-color="@mid"/><stop offset=".44" stop-color="@light"/><stop offset="1" stop-color="@sky"/>
  </linearGradient>
  <linearGradient id="lake">
    <stop stop-color="@mid"/><stop offset=".65" stop-color="@sky"/><stop offset="1" stop-color="@mid"/>
  </linearGradient>
</defs>
<circle cx="234" cy="51" r="137" fill="url(#glow)"/>
<circle cx="234" cy="51" r="23" fill="#fffce5"/>
<path fill="url(#mist)" d="M0 81L45 49L54 51L86 30L97 41L105 43L140 71L162 60L176 66L197 54L206 52L239 74L251 70L286 39L304 47L340 18L360 31V115H0Z"/>
<path fill="#fffce5" opacity=".26" d="M86 30L97 41L105 43L140 71L105 53L98 51L91 43L89 45ZM286 39L248 73L267 63L278 51L279 54ZM340 18L304 47L314 45L327 37L332 33Z"/>
<path fill="url(#glass)" d="M0 28L44 58L65 55L116 85L146 79L168 85L228 75L278 58L296 68L360 37V115H0Z"/>
<ellipse cx="217" cy="69" rx="100" ry="50" fill="url(#glow)" opacity=".51"/>
<path fill="url(#silk)" d="M0 64L39 77L58 87L109 93L162 102L215 91L246 80L274 81L311 68L360 60V109H0Z"/>
<path fill="url(#lake)" d="M0 104L121 106L185 104L262 106L360 98V145H0Z"/>
<path fill="url(#deep)" d="M0 80L39 89L76 103L110 106L138 112L99 115L127 120L0 132ZM360 82L327 91L306 100L269 106L302 109L360 106Z"/>
<path fill="@ink" d="M0 109L66 121L88 130L161 145H0ZM360 96L313 115L289 117L248 130L159 145H360Z"/>
<path stroke="#fffcee" opacity=".79" stroke-width=".85" d="M209 108h28M251 110h8M222 112h24M181 113h18M201 115h29M237 116h15M164 118h9M216 120h29M180 122h21M209 124h21M249 123h10M133 127h50M194 129h37M157 135h47"/>`
