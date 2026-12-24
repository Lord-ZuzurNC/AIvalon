---
name: AIvalon
description: A local AI-roleplay app dressed as a mythic isle at dusk.
colors:
  primary: "#cc9f45"
  night-canvas: "#121020"
  parchment: "#e8e2d4"
  mist-muted: "#938c9c"
  shore-line: "#2a2740"
  lantern-gold: "#cc9f45"
  lantern-gold-fill: "#c0923a"
  lantern-gold-bright: "#e4bd6c"
  ember-ink: "#1c1526"
  twilight-lilac: "#9b94b3"
  twilight-fill: "#433e63"
  twilight-fill-hover: "#534c78"
  vault-violet: "#3b1f5e"
  heading-gold-1: "#e4c583"
  heading-gold-2: "#d4af6a"
  heading-gold-3: "#c7a263"
  card-night: "#181527"
  card-night-raised: "#1d1a30"
  field-night: "#19172a"
  field-border: "#332e4d"
  placeholder-mist: "#8d86a0"
  dusk-blue: "#6b95cc"
  lantern-yellow: "#b39d60"
  danger-rose: "#e06c75"
  danger-rose-bright: "#ff8690"
  success-green: "#7fd88f"
  sky-violet-haze: "rgba(108, 79, 168, 0.28)"
  image-scrim: "rgba(0, 0, 0, 0.85)"
  image-label-shadow: "rgba(0, 0, 0, 0.8)"
  pin-scrim: "rgba(0, 0, 0, 0.6)"
  night-scrim: "rgba(18, 16, 32, 0.72)"
  glass-ink: "#08070f"
  glass-ink-raised: "#17142a"
  vault-badge-gold: "{colors.lantern-gold}"
  pin-validate-fill: "#4caf7d"
  pin-glow: "rgba(204, 159, 69, 0.55)"
  danger-inverse: "{colors.ember-ink}"
  gold-speaker-rule: "rgba(204, 159, 69, 0.45)"
  skydust: "{colors.parchment}"
  sky-gold-top: "rgba(204, 159, 69, 0.22)"
  sky-gold-edge: "rgba(204, 159, 69, 0.16)"
  image-label-color: "{colors.parchment}"
  image-control-color: "{colors.parchment}"
shadows:
  dropdown-shadow: "0 0.25rem 0.75rem rgba(0, 0, 0, 0.4)"
typography:
  display:
    fontFamily: "Georgia, 'Iowan Old Style', 'Palatino Linotype', 'Book Antiqua', serif"
    fontSize: "2rem"
    fontWeight: 700
    lineHeight: 1.125
    letterSpacing: "0.01em"
  headline:
    fontFamily: "Georgia, 'Iowan Old Style', 'Palatino Linotype', 'Book Antiqua', serif"
    fontSize: "1.75rem"
    fontWeight: 700
    lineHeight: 1.15
    letterSpacing: "0.01em"
  title:
    fontFamily: "Georgia, 'Iowan Old Style', 'Palatino Linotype', 'Book Antiqua', serif"
    fontSize: "1.5rem"
    fontWeight: 700
    lineHeight: 1.175
    letterSpacing: "0.01em"
  brand:
    fontFamily: "Georgia, 'Iowan Old Style', 'Palatino Linotype', 'Book Antiqua', serif"
    fontSize: "1.2rem"
    letterSpacing: "0.03em"
  body:
    fontFamily: "system-ui, 'Segoe UI', Roboto, Oxygen, Ubuntu, Cantarell, Helvetica, Arial, sans-serif"
    fontSize: "1rem"
    fontWeight: 400
    lineHeight: 1.5
  label:
    fontFamily: "system-ui, 'Segoe UI', Roboto, Oxygen, Ubuntu, Cantarell, Helvetica, Arial, sans-serif"
    fontSize: "0.8rem"
    fontWeight: 700
    fontFeature: "tnum"
  button:
    fontSize: "0.9375rem"
rounded:
  pill: "0.4rem"
  base: "0.5rem"
  bubble: "1rem"
  bubble-speaker-corner: "0.25rem"
  round: "50%"
spacing:
  hairline: "0.125rem"
  xs: "0.4rem"
  sm: "0.75rem"
  md: "1rem"
  lg: "1.5rem"
components:
  button-primary:
    backgroundColor: "{colors.lantern-gold-fill}"
    textColor: "{colors.ember-ink}"
    rounded: "{rounded.base}"
  button-secondary:
    backgroundColor: "{colors.twilight-fill}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.base}"
  button-secondary-hover:
    backgroundColor: "{colors.twilight-fill-hover}"
  button-danger:
    backgroundColor: "{colors.danger-rose}"
    textColor: "{colors.ember-ink}"
    rounded: "{rounded.base}"
  button-create:
    backgroundColor: "{colors.lantern-gold-fill}"
    textColor: "{colors.ember-ink}"
    rounded: "{rounded.round}"
    size: "2.5rem"
  nav-item:
    textColor: "{colors.parchment}"
    rounded: "{rounded.base}"
    padding: "0.5rem 0.75rem"
  nav-item-active:
    backgroundColor: "{colors.lantern-gold-fill}"
    textColor: "{colors.ember-ink}"
  input:
    backgroundColor: "{colors.field-night}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.base}"
  vignette-card:
    backgroundColor: "{colors.card-night}"
    rounded: "{rounded.base}"
  count-pill-visible:
    backgroundColor: "{colors.lantern-gold}"
    textColor: "{colors.vault-violet}"
    rounded: "{rounded.pill}"
    padding: "0.1rem 0.5rem"
  count-pill-vaulted:
    backgroundColor: "{colors.vault-violet}"
    textColor: "{colors.lantern-gold}"
    rounded: "{rounded.pill}"
    padding: "0.1rem 0.5rem"
  count-pill-state:
    backgroundColor: "{colors.twilight-fill}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.pill}"
    padding: "0.1rem 0.5rem"
  chat-bubble-narrator:
    backgroundColor: "{colors.card-night}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.bubble}"
    padding: "0.55rem 0.85rem"
  chat-bubble-user:
    backgroundColor: "{colors.card-night-raised}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.bubble}"
    padding: "0.55rem 0.85rem"
  chat-reply-notice:
    backgroundColor: "{colors.card-night}"
    textColor: "{colors.mist-muted}"
  chat-message-delete:
    backgroundColor: "{colors.card-night}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.base}"
  chat-phone-rail:
    backgroundColor: "{colors.night-canvas}"
    textColor: "{colors.parchment}"
  new-chat-dialog:
    backgroundColor: "{colors.card-night}"
    textColor: "{colors.parchment}"
    rounded: "{rounded.base}"
  chat-composer-hint:
    textColor: "{colors.mist-muted}"
---

# Design System: AIvalon

## Overview

**Creative North Star: "The Isle at Dusk"**

AIvalon borrows its name from Avalon, and its look from the hour that island is said to appear: the sky gone indigo-black, a violet haze low on the water, and one lantern of aged gold showing the way. The user arrives here to step into a story, often late at night and for hours, so the world stays dim, warm and quiet, and the only bright thing on screen is whatever they should touch next.

The system is built on Pico.css's classless base, re-tinted through Pico's own custom properties in `web/static/tokens.css`, so every bare element (buttons, inputs, dialogs, tables) inherits the isle without its own rule. Headings speak in an old-style serif; everything the user operates speaks in the system sans. No web fonts, no CDN, no image assets for atmosphere: the app ships as one binary and must look identical offline.

Going forward the isle gets calmer, not louder. Depth comes from tonal layers of night (canvas, card, raised card); the fixed haze-and-stardust background stays on the page canvas.

**Key Characteristics:**
- One accent, rationed: Lantern Gold marks actions, links, and the active state, nothing else.
- Parchment text on near-black indigo, never pure white on pure black.
- Serif for headings and the brand, system sans for the working interface.
- Prose-first chat: messages read as flowing narration, with a reading column capped at 860px.
- Flat tonal layering; atmosphere is ambient, never a surface treatment on components.

## Colors

`web/static/tokens.css` is the CSS source of truth for theme tokens.

A night palette of indigo blacks and parchment, lit by a single aged-gold lantern, with one saturated violet reserved for the Vault.

### Primary
- **Lantern Gold** (#cc9f45): links, focus rings (solid, 2px), active borders, the brand wordmark, the visible-count pill. The one accent.
- **Lantern Gold Fill** (#c0923a): filled primary buttons and the active nav item background; hover brightens to **Lantern Gold Bright** (#e4bd6c, text) / #d4af5c (fill).
- **Ember Ink** (#1c1526): text on any gold fill.

### Secondary
- **Twilight Lilac** (#9b94b3): secondary text accents and the user’s speaker rule.
- **Twilight Fill** (#433e63, hover #534c78): secondary buttons, nav hover, avatar fallbacks.

### Tertiary
- **Vault Violet** (#3b1f5e): only for things hidden in the Vault (vaulted-count pill, vault marker). Gold on violet and violet on gold both clear 4.5:1.

### Neutral
- **Night Canvas** (#121020): page background.
- **Card Night** (#181527) and **Card Night Raised** (#1d1a30): cards, narrator bubbles, and the raised layer (user bubbles, code, card sections).
- **Field Night** (#19172a) with **Field Border** (#332e4d): form fields; **Placeholder Mist** (#8d86a0) for placeholders.
- **Parchment** (#e8e2d4): body text. **Mist Muted** (#938c9c): secondary text. **Shore Line** (#2a2740): hairline borders and dividers.
- **Heading Golds** (#e4c583 h1, #d4af6a h2, #c7a263 h3): headings step down from pale to deep gold; h4–h5 use Parchment, h6 Mist Muted.

### Content colors (chat only)
- **Dusk Blue** (#6b95cc, upright, 4.71:1 on the lightest background glow): actions and narration delimited by asterisks. The formatter removes the asterisks.
- **Coloured narration** is on by default. Turn it off under Story → Appearance, beside List/Bubbles, to read actions and narration in Parchment italics. Dialogue keeps Lantern Yellow. The browser remembers the choice across chats and applies it before rendering messages.
- **Lantern Yellow** (#b39d60, weight 600, 7.06:1 on Night Canvas): dialogue in straight double quotes, curly double quotes, or guillemets. The formatter preserves the quote marks.
### Status colors
- **Danger Rose** (#e06c75) fills destructive controls with Ember Ink text (5.55:1). **Danger Rose Bright** (#ff8690) is the hover state for unfilled destructive glyphs.
- **Success Green** (#7fd88f) marks positive status and validation feedback.

### Named Rules
**The One Lantern Rule.** Gold marks what the user can act on or where they are. If a gold element is neither clickable nor the current location, it is wrong (Heading Golds are the single typographic exception).

**The Vault Is Violet Rule.** Vault Violet means "hidden in the Vault" and nothing else; never use it as decoration or as a second accent.

### Light theme

The Isle at Dawn uses warm paper, violet ink, and aged gold. Dark is the default.
The sun/moon button beside the language badge toggles Light theme (Thème clair)
in the expanded sidebar, icon rail, and phone drawer. The browser saves the choice
in `aivalon-theme` and applies it before loading styles on every page, including
the startup screen.

| Role | Light values |
| --- | --- |
| Paper and ink | Canvas `#f4efe4`, card `#fbf8f1`, raised card and code background `#efe8da`, ink `#2a2238`, muted and placeholder `#5e5569`, hairline `#e0d7c6` |
| Fields | Paper `#fffdf8`, border `#d8cfbd` |
| Primary | Gold text and focus `#745017`, hover text `#62400e`, fill `#c0923a`, hover fill `#ab7e2c`, fill text `#1c1526` |
| Secondary | Lilac text and code `#5d5480`, hover text `#4c436b`, fill `#e3ddf0`, hover fill `#d6cfe8`, ink on fills |
| Vault | Violet `#3b1f5e` and badge gold `#cea052` |
| Headings | h1 `#744f16`, h2 `#754f20`, h3 `#765124`, h4–h5 ink, h6 muted |
| Chat prose | Narration `#2f578d`, dialogue `#6c5218` |
| Status | Danger `#a82c3a`, danger hover `#852130`, danger fill text `#fffdf8`, success `#28643a`, PIN validation fill `#72b58c` |
| Atmosphere | Lilac haze `rgba(187, 165, 218, 0.19)`, peach top glow `rgba(230, 177, 127, 0.18)`, gold edge glow `rgba(225, 179, 105, 0.12)`, gold specks `#a98b59` at 35–50% |
| Scrims and glass | Canvas scrim at 72%, paper glass `#f7f3ea` at 93%, raised glass `#efe8da` at 96%, paper composer hint halo, paper labels on the dark image scrim |

## Typography

**Display Font:** Georgia, with Iowan Old Style, Palatino Linotype, Book Antiqua, serif fallbacks. Old-style and bookish; used for h1–h3 and the brand, with slight tracking (0.01em, 0.03em on the brand).
**Body Font:** the system sans stack inherited from Pico. Neutral and native on every OS, so the working UI never competes with the story.

### Hierarchy
- **Display** (700, 2rem, 1.125): page titles (h1), in the palest Heading Gold.
- **Headline** (700, 1.75rem, 1.15): section titles (h2).
- **Title** (700, 1.5rem, 1.175): sub-sections and dialog titles (h3).
- **Body** (400, 1rem, 1.5): all reading and form text. Pico scales the root size up on wider viewports; chat prose stays inside the 860px column.
- **Label** (700, 0.8rem, tabular numerals): count pills, badges, small metadata. Counts and versions always use `tabular-nums`.
- **Button** (0.9375rem): default button text, with the Label size for compact controls.

### Named Rules
**The Two Voices Rule.** Serif tells the story (headings, brand); sans runs the machine (controls, forms, metadata). Never set a button, input, or label in the serif.

## Layout

A two-column shell: a sticky left rail and a single reading column.

- **Sidebar rail:** 220px wide on desktop, full viewport height (`100dvh`), sticky, bordered right with Shore Line. A toggle collapses it to an icon-only rail. Below 640px the rail is 48px wide with icons only. On a phone chat session, the header menu opens a rail up to 220px wide with icons and localized text labels. A Night Scrim covers the chat behind it. The icon rail and labeled drawer keep phone navigation hit areas and focus outlines inside the viewport. Tapping the scrim or pressing Escape closes the rail and returns focus to the menu button.
- **Main column:** `max-width: 860px`, padding 1.5rem on desktop. Phone chat sessions use 0.75rem side padding. Message prose is capped at the smaller of 68ch and 34em in both layouts, including the streaming preview. List messages use speaker rules.
- **Grids:** card lists use `repeat(auto-fit, minmax(10rem, 1fr))` with a 1rem gap, so a single card fills the row instead of sitting at the minimum.
- **Chat bubbles** (optional layout): max width `min(75%, 34rem)` on desktop and 95% on phones; narrator and characters left, user right.
- **Spacing rhythm:** 0.125rem (nav gaps), 0.4rem (corner inset of overlays), 0.75rem (message spacing, nav padding), 1rem (grid gaps), 1.5rem (page and rail padding).
- **Breakpoints:** 640px for the phone layout, 1200px for the docked session panel and its visible Story label. Pico handles the base sizing tiers.
- **Reduced motion:** Loading dots stay still and the sidebar changes width instantly when reduced motion is enabled.
- **Forced colors:** States drawn only by fill or border tint use system colors instead: SelectedItem for the current nav item, a Highlight underline for the selected tab, a dashed border for the vaulted count, ✓/✕ for backend status, CanvasText for loading dots, score bars and bubble outlines.

## Elevation & Depth

Flat by default: depth is tonal (Night Canvas, then Card Night, then Card Night Raised), with Shore Line hairlines separating layers. Shadows appear only where something truly floats.

**Shadow Vocabulary:**
- Filled PIN shapes on the Vault pad use a 0.9rem drop shadow in Pin Glow.
- Options and language dropdowns use `--dropdown-shadow`, a `0 0.25rem 0.75rem` black shadow at 40% opacity in dark and 18% in light.

**Atmosphere:** a fixed page background of three soft radial glows (gold top, Sky Violet Haze at lower left, gold lower right) plus a faint 1px stardust layer. It lives on `body` only.

**Scrims:** Night Scrim is Night Canvas at 72% opacity for the Story panel, chat and message delete dialogs, and phone chat rail. PIN Scrim is 60% black for the Vault keypad. Image Scrim is 85% black for labels and controls over imagery. Image Label Shadow preserves the existing 80% black text shadow.

Over a chat background image, messages use Glass Ink at 65% opacity in dark and 93% in light. User bubbles use Glass Ink Raised at 70% in dark and 96% in light. Both layouts blur the image behind messages by 14px. The composer blurs scrolling content underneath by 16px, with a mask that fades along the top and, on wider screens, the sides. Over a background image, the composer hint uses 2px, 6px, and 10px Glass Ink text shadows to keep the text legible.

### Named Rules
**The Calm Water Rule.** Use tonal layers for depth. The PIN glow, dropdown shadows, chat glass and composer effects, and the page’s haze and stardust have the roles described above.

## Shapes

Gently rounded throughout: 0.5rem (Pico's `--pico-border-radius`) on buttons, inputs, cards, nav items, and dialogs; 0.4rem on small count pills; 1rem on chat bubbles, with a 0.25rem Bubble Speaker Corner; full circles for icon-only actions (create, delete-on-card). Character and world cards are portrait (2:3) with the image cropped to cover and the name laid on an Image Scrim. Chat messages over a background image go edge to edge (radius 0, bleeding into the page padding).

Borders are hairlines: 1px Shore Line for dividers, a 2px left speaker rule in list messages.

## Components

### Buttons
Pico's buttons, re-tinted. **Primary:** Lantern Gold Fill with Ember Ink text, 0.5rem radius; hover brightens the fill. **Secondary** (`.secondary`, styled by AIvalon since classless Pico has no modifiers): Twilight Fill with Parchment text, hover #534c78. **Danger** (`.button-danger`): Danger Rose fill with Ember Ink text. **Create** (`.create-button`): a 2.5rem gold circle with a single glyph and a 44 × 44px minimum on phones. **Icon triggers** (import, vault, view toggle): bare gold glyphs, no fill or border. Focus on all of them: 2px solid Lantern Gold outline, 2px offset, `:focus-visible` only.

Story panel tabs and phone sidebar controls (navigation links, language switcher, and theme toggle) use a −2px focus outline offset to keep the ring inside the control and clear of overflow clipping.

### Chat controls
The sticky chat header uses a 1.5rem title capped at two balanced lines and a 2rem round avatar when available, with a Twilight Fill circle behind fallback initials. A Shore Line border separates the header from the story at every width. On phones the header starts at the top of the page and the 1.2rem title fits on one line. The sidebar rail replaces the standalone back link on desktop. The 44 × 44px rail toggle and back arrow sit before the avatar in the sticky header. Story stays at the right. The header has a flat Lantern Gold open-book button with a tooltip and a 44 × 44px minimum hit area. At 1200px and wider the button also shows the Story label and the panel docks alongside the chat. An expanded Story button uses Twilight Fill. The panel opens with focus on its Story heading. The close button uses Mist Muted with Twilight Fill on hover and a 2px Lantern Gold keyboard focus ring. On phones the panel is a full-width sheet with a stable 85dvh height and internal scrolling. Its 1rem semibold section headings sit below the 1.2rem panel title. The tabs are Summary (session, persona, and world), Characters, Appearance (background and List/Bubbles layout), and Gallery when an image backend profile exists. Appearance uses 1rem semibold Parchment sans headings for Background and Chat layout. The browser remembers the layout choice. Generate image uses a flat Mist Muted icon and label above the composer when an image backend profile exists and demo mode is off.

### Composer hint
The composer shows a dismissible Mist Muted hint beneath the input at 640px and wider. It covers action and dialogue formatting, Shift+Enter for a line break, ↑ to edit the last user message, and Alt+R to regenerate the last available AI reply. On phones a compact formatting hint stays visible until dismissed, so focusing the input does not move Send. The hint is spaced 0.4rem from the input, and the dismiss control has a 44 × 44px minimum hit area on phones. The browser remembers dismissal across both layouts.

### Navigation (sidebar)
Vertical list of full-width links, 0.5rem × 0.75rem padding, 0.5rem radius, Parchment text, no underlines anywhere. Inactive links turn Lantern Gold Bright on hover and focus over a Twilight Fill background. Current page (`aria-current="page"`): Lantern Gold Fill with Ember Ink. Collapsed and mobile states show each item's line-art SVG in `currentColor`. Phone navigation links have a 44 × 44px minimum target. A two-letter language badge and the About link sit at the bottom of the rail.

### Inputs
Field Night background, Field Border, Parchment text, Placeholder Mist placeholder; active border turns Lantern Gold. Selects, textareas and checkboxes follow Pico with the same tokens.

### Vignette cards (Characters, Worlds)
2:3 portrait, Card Night background, 0.5rem radius, image `object-fit: cover`, or a Twilight Fill tile with a large initial when there is no image. The name sits at the bottom in bold Parchment on an Image Scrim. Corner overlays at 0.4rem inset: a delete circle (top right, Danger Rose glyph on Image Scrim) and count pills (top left). In the new chat picker, selected cards use a Lantern Gold border and check badge. Each picker card pairs a fixed 2:3 portrait with a Card Night label area sized for three lines of Parchment text. Each picker button exposes the full name to assistive technology. Fallback initials also use Parchment.

### New chat dialog
Characters appear before Title. Persona and World each use muted help beneath their selector. The default persona option shows the localized built-in name in parentheses. The form body scrolls under a fixed dialog header and above an always-visible Start chat footer. On phones the close button and More options row have hit areas of at least 44 × 44px.

### Chat list
Chat list rows show the first attached character’s primary avatar or initial, a Parchment title, a one-line Mist Muted excerpt, and the localized relative time of the last message. On phones the excerpt and time use the 0.8rem Label size, and the excerpt keeps its ellipsis. Titles turn Lantern Gold on hover and keyboard focus. Sessions are sorted by latest activity, and each row retains its options menu with a 44 × 44px trigger at every width.

### Count pills (signature)
Two pills side by side, 0.8rem bold tabular numerals, 0.4rem radius, gold border: **visible** count is gold fill with violet text; **vaulted** count is violet fill with gold text. The swap is the meaning.

Game State suggestion counts use the same size, weight, numerals, and radius with Twilight Fill and Parchment text.

### AIrena progress bars

Score bars use Twilight Lilac over a Shore Line track, with a 0.4rem height and the base corner radius.

### Chat messages (signature)
Default layout is prose: each message is a block with a hairline bottom border and a 2px left rule, gold at 45% for the narrator and characters, and Twilight Lilac for the user (6.50:1 on Night Canvas and 5.86:1 on Card Night Raised). Inside, upright Dusk Blue marks actions and semibold Lantern Yellow marks dialogue, including its quote marks. The optional bubble layout turns the same messages into 1rem-radius bubbles (narrator and characters on Card Night, user on Card Night Raised) with alignment and fill identifying the speaker. Player names are visually hidden in bubbles and available to screen readers. Phone list messages put the speaker on a separate line in 0.8rem semibold. Message menus use localized names with the speaker and message position. The branch action shows a muted description below its label. Menu triggers use a 2px Lantern Gold focus outline. Home and End on a message menu trigger focus the first and last message triggers. On phones, the bubble menu sits in the top-right padding with a 44 × 44px target and prose uses the full bubble width below the trigger. Inline editing hides the composer while keeping the speaker and menu trigger visible. The textarea is labeled with the speaker and grows up to 60dvh. Save & regenerate appears on the latest user message only. Cancel and Escape close an unedited form immediately. After edits, the first Cancel or Escape shows a muted discard prompt. Press either again to discard the edits. After a send, the composer regains focus and the view lands at the latest message.

### Chat and message delete confirmation
The chat list and message menus open the same native dialog pattern. For a chat it quotes the title and warns that all messages will be deleted. For a message it quotes up to 120 characters of plain text and warns that later messages will be deleted. Cancel receives initial focus. Delete uses the existing confirmed POST. With JavaScript disabled, a submit control opens the full-page confirmation.

### Reply status
A reply failure or an unanswered message uses a Card Night system notice with Mist Muted text and a small information icon. The status region sits outside the story messages and has no speaker rule. Retry uses the Twilight Fill secondary button treatment. The Lantern Gold model settings link sits at least 0.75rem away and lands on the chat’s AI model in Settings. The model name opens its Test connection form. When an AI model is unreachable, the notice names the model profile and suggests trying again in a moment. Technical details collapse below the notice. The action row scrolls above the sticky composer. Only one reply notice occupies the live status area at a time. While the last turn is unanswered, a reload shows the last known plain-language server failure for that turn. Untouched turns use the generic unanswered notice. Both controls have 44px minimum touch targets on phones.

The waiting status names the writer in Mist Muted for single-character chats. Group and freeform chats use neutral copy and a streaming preview without a speaker rule. A second muted line appears after ten seconds without a token. The streaming preview takes over when the first token arrives.

### Vault PIN pad
A modal numeric keypad with a row of glowing gold PIN shapes, one per digit entered. The tray uses a Shore Line border and shows a Lantern Gold focus ring while the PIN input has focus. Backspace, validate, and cancel are separate keys.

## Do's and Don'ts

### Do:
- **Do** set every color through a Pico custom property or the tokens above; define theme values in the corresponding `:root[data-theme]` block.
- **Do** keep Lantern Gold (#cc9f45) for actionable and current-location elements only.
- **Do** use the 2px solid Lantern Gold `:focus-visible` outline on every focusable control, including flat icon buttons.
- **Do** keep chat prose inside the 860px column and use tabular numerals for counts.
- **Do** check a new screen at phone width (under 640px, 48px icon rail) and with French strings, which run longer.
- **Do** use Image Scrim for labels on imagery and the theme’s glass surfaces for chat over a background image.

### Don't:
- **Don't** add a second accent color, or use Vault Violet (#3b1f5e) for anything outside the Vault.
- **Don't** add new glows, gradients, or shadows to components; depth comes from Card Night and Card Night Raised.
- **Don't** load web fonts or any asset from a CDN.
- **Don't** underline links; color already marks them.
- **Don't** set controls or labels in the serif, or headings in the sans.
- **Don't** use pure white (#fff) for body text.
- **Don't** turn the sidebar into a horizontal top bar on mobile.
