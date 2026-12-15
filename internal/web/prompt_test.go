package web

import "github.com/Lord-ZuzurNC/AIvalon/internal/prompt"

// Keep the existing web tests exercising the extracted implementations.
var modelContextBudget = prompt.ModelContextBudget
var buildNarratorMessages = prompt.BuildNarratorMessages
var buildNarratorPrompt = prompt.BuildNarratorPrompt

const sceneStartPlaceholder = prompt.SceneStartPlaceholder

var alternateRoles = prompt.AlternateRoles
var truncateHistoryToBudget = prompt.TruncateHistoryToBudget

const runawayPeriodMin = prompt.RunawayPeriodMin
const runawayPeriodMax = prompt.RunawayPeriodMax
const runawayMinRepeats = prompt.RunawayMinRepeats

var repeatedTailRun = prompt.RepeatedTailRun
var stripTrailingRepeats = prompt.StripTrailingRepeats
var languageInstruction = prompt.LanguageInstruction
var substituteCardMacros = prompt.SubstituteCardMacros
var renderCharactersBlock = prompt.RenderCharactersBlock
var historyRole = prompt.HistoryRole
var namePrefixed = prompt.NamePrefixed
var stripLeadingLabel = prompt.StripLeadingLabel
var cutAtPersonaLine = prompt.CutAtPersonaLine
var resolveLorebookContent = prompt.ResolveLorebookContent
var keysMatch = prompt.KeysMatch
