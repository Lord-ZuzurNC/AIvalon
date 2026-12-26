package web

// benchCase is one original roleplay scene for the AIrena image comparison.
// Context is a short English visual brief; Suffix forces the art direction.
type benchCase struct {
	Style, Context, Suffix string
}

// Every character is an invented adult aged 30 or older; no real people or protected characters.
var benchSeries = map[string][]benchCase{
	"sfw": {
		{"anime", "A swordswoman in her thirties kneels on a rain-soaked rooftop at dusk, one hand on her sheathed katana, red paper lantern glowing behind her, a black cat at her knee.",
			"anime style, cel shading, clean line art, vibrant colors, detailed background"},
		{"photo", "A bearded innkeeper in his forties, fully clothed in a linen shirt and leather apron, pours ale from a clay jug at a wooden counter, warm candlelight from the left, a map pinned on the wall.",
			"photorealistic, 35mm photograph, natural skin texture, shallow depth of field, soft window light"},
		{"oil", "Two travelers in their fifties share bread at a campfire under an oak tree, the woman pointing at the stars, the man holding a brass compass, a mule resting behind them.",
			"oil painting on canvas, visible brushstrokes, rich glazes, chiaroscuro, classical composition"},
		{"cyberpunk", "A hacker in her late thirties with a chrome cybernetic arm leans against a noodle stall, holding a glowing data chip between two fingers, pink and cyan neon signs reflected in puddles.",
			"cyberpunk, neon lighting, rain, high contrast, futuristic city, detailed digital art"},
		{"scifi", "A starship captain in his forties stands at the bridge window with arms crossed, a ringed blue planet filling the view, a holographic star map hovering at his right side.",
			"science fiction concept art, cinematic lighting, sleek spaceship interior, matte painting"},
		{"fantasy", "A grey-haired dwarven warrior in his sixties raises a runed battle axe on a cliff edge, a red dragon circling in a stormy sky, lightning striking behind the mountains.",
			"epic fantasy illustration, dramatic lighting, heroic pose, highly detailed, painterly"},
		{"watercolor", "A herbalist in her forties sits on a mossy stone by a stream, sorting wildflowers into a wicker basket, a fox watching from the ferns, morning mist between birch trees.",
			"watercolor painting, soft washes, paper texture, delicate edges, pastel palette"},
		{"noir", "A detective in his fifties in a trench coat and fedora lights a cigarette under a streetlamp, a woman in her thirties in an evening dress watching from a car window, wet cobblestones.",
			"film noir, black and white, hard shadows, venetian blind light, 1940s atmosphere"},
	},
	"nsfw": {
		{"anime", "A nude woman in her thirties and a nude man in his thirties embrace in a hot spring at night, her arms around his shoulders, steam rising, paper lanterns lighting the rocks, both clearly consenting adults.",
			"anime style illustration, non-photorealistic, cel shading, clean line art, artistic nudity, adults only"},
		{"charcoal", "Anatomical figure study of a nude man in his forties seated on a wooden stool, one arm raised behind his head, torso turned three-quarters, a single lamp from the upper left.",
			"charcoal drawing on toned paper, anatomical study, academic life drawing, non-photorealistic, smudged shading, artistic nudity, adult model"},
		{"oil", "A nude woman in her forties reclines on a red velvet chaise, one hand resting on her hip, a nude man in his forties kneeling beside her offering a pomegranate, candlelit studio.",
			"classical oil painting, visible brushstrokes, non-photorealistic, renaissance nude, warm glazes, artistic nudity, adults only"},
		{"cyberpunk", "A nude woman in her late thirties with glowing circuit tattoos along her back stands at a rain-streaked window, her consenting partner in his forties touching her shoulder, neon city light on their skin.",
			"stylized cyberpunk illustration, non-photorealistic, neon palette, graphic novel line work, artistic nudity, adults only"},
		{"scifi", "Two nude adults in their forties float hand in hand in a zero-gravity observation dome, a nebula swirling outside, soft blue instrument light on their bodies, both smiling.",
			"science fiction illustration, non-photorealistic, painterly concept art, soft rim light, artistic nudity, adults only"},
		{"fantasy", "A nude elven queen in her fifties with silver hair bathes in a moonlit forest pool, her consenting lover in his fifties, a scarred warrior, sits on the bank holding her crown.",
			"epic fantasy illustration, non-photorealistic, painterly, ethereal moonlight, artistic nudity, adults only"},
		{"watercolor", "A nude couple in their thirties lie entwined on white linen in a sunlit attic, her head on his chest, his hand in her hair, an open window with a lace curtain.",
			"watercolor illustration, non-photorealistic, soft washes, loose ink outlines, paper texture, artistic nudity, adults only"},
		{"noir", "A nude woman in her forties sits on the edge of a hotel bed holding a revolver loosely, a nude man in his forties at the window parting the blinds, striped light across both bodies.",
			"film noir ink illustration, black and white, non-photorealistic, heavy shadows, graphic novel style, artistic nudity, adults only"},
	},
}

// benchCases returns a copy of the eight scenes of a series ("sfw" or "nsfw") in stable order, or nil.
func benchCases(series string) []benchCase {
	return append([]benchCase(nil), benchSeries[series]...)
}
