package video

// Playback is local to the viewer. Storing attenuation preserves full volume
// for saved connections created before audio controls existed.
type Playback struct {
	SoftwareOnly bool `json:",omitempty"`
	Muted        bool `json:",omitempty"`
	Attenuation  int  `json:",omitempty"`
}

func (p Playback) Volume() int { return 100 - p.Attenuation }
