package imagegen

type Character struct {
	Name       string `json:"name"`
	Appearance string `json:"appearance"`
	Clothing   string `json:"clothing"`
	Action     string `json:"action"`
	Position   string `json:"position"`
}

type Scene struct {
	Background string      `json:"background"`
	Shot       string      `json:"shot"`
	Characters []Character `json:"characters"`
}

type Settings struct {
	Checkpoint, Family, NegativePrompt, StyleSuffix, Sampler, Scheduler string
	Steps, Width, Height                                                int
	CFG                                                                 float64
	Seed                                                                int64
}
