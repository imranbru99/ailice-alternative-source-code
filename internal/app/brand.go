package app

import "github.com/imranbru99/ailice-alternative-source-code/internal/platform"

// Brand describes the product to the platform.
var Brand = platform.Brand{
	Name:        "Headwater",
	Tagline:     "Follow every answer back to its spring",
	Description: "Research with small language models that you can check. A question becomes a tree of smaller ones, and every line of the answer leads to the place where it was read. Open source, one Go program.",
	Repo:        "https://github.com/imranbru99/ailice-alternative-source-code",
	Mark:        "wave",
	Metrics:     map[string]string{"inquiries": "inquiries", "tries": "measured tasks"},
	Features: []platform.Feature{
		{Icon: "layers", Title: "A tree you can work on", Text: "Watch a question split into smaller ones. Cut off a branch, ask it differently, add a source, or take a branch over yourself while the rest goes on."},
		{Icon: "search", Title: "No quotation without its place", Text: "Words that do not stand in the source are refused. What stands there gets its page, paragraph, line or table row, and one click opens it."},
		{Icon: "bolt", Title: "Contradictions side by side", Text: "Two sources, two numbers? They are put next to each other, and a calculation that needs the number waits until somebody decides."},
		{Icon: "code", Title: "Sums with their steps", Text: "Calculations use exact fractions and name the findings they were made from. If a finding falls, the sum is done again."},
		{Icon: "cpu", Title: "Work in small bites", Text: "Five small jobs, each with a short request and a fixed form. A wrong form is refused, asked for once more, and then the job is done by rules."},
		{Icon: "chart", Title: "Which model for which job", Text: "Give several models the same tasks with known answers. Compare right answers, form, time and price, then choose for each job."},
		{Icon: "card", Title: "Limits that hold", Text: "Levels, branches, pages, tokens, minutes and money. A request is paid from the limit before it is sent, also when several branches work at once."},
		{Icon: "clock", Title: "Ask again next month", Text: "Repeat an inquiry by hand, weekly or monthly. You see which findings are new, which figures moved and which sentences are gone."},
		{Icon: "file", Title: "Copies with a check sum", Text: "Web pages, PDF, Word, Excel, CSV and text are kept as they were read, with date and SHA-256. Delete one, and its traces go too."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "No. Without one, written rules divide questions, search by words, copy the best sentence and compare figures. Everything stays marked as made by rules. Rules understand no meaning, so a question in other words than the source may stay empty. A model helps there."},
		{Q: "Which models work?", A: "Any service with an OpenAI-compatible address, also on your own computer. The requests are short on purpose, so that small models can do them. How good a certain model is, the bench tells you with your own tasks."},
		{Q: "Does a genuine quotation mean that the answer is true?", A: "No. It means that the source says so. The source can be wrong or old, and a model can choose a sentence that does not fit. That is why the place is always one click away, and why doubts and contradictions are shown."},
		{Q: "Can a web page give orders to the program?", A: "Text of a page can never start a branch, change a limit, or have an address opened by its words. Links are followed only on the same site and only within the limit of pages. A model can still be fooled into a wrong statement, but a quotation that does not exist is refused."},
		{Q: "Does it search the whole web?", A: "Only if you connect a SearXNG search service of your own. Otherwise it reads the links you name, fitting pages on the same sites, and your files."},
		{Q: "What happens after a crash?", A: "The work goes on. A request that was out may have been paid already, so it counts and is not sent again. That step is done by rules, and the diary says so."},
		{Q: "Who sees my inquiries?", A: "Your team, or only you if you choose that. API keys never read private inquiries. A report is public only while you share its link."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Brook", Blurb: "For one person with questions.", Price: 0, Limits: map[string]int64{"seats": 2, "inquiries": 30, "sources": 200, "outlines": 5, "tries": 300}, Perks: []string{"30 inquiries a month", "200 kept sources", "5 outlines", "2 people"}},
		{Key: "team", Name: "River", Blurb: "For a team that has to show where it knows it from.", Price: 2900, Limits: map[string]int64{"seats": 10, "inquiries": 500, "sources": 5000, "outlines": 100, "tries": 10000}, Perks: []string{"500 inquiries a month", "5,000 kept sources", "100 outlines", "10 people"}},
		{Key: "basin", Name: "Basin", Blurb: "For organisations that research every day.", Price: 9900, Limits: map[string]int64{"seats": -1, "inquiries": -1, "sources": -1, "outlines": -1, "tries": -1}, Perks: []string{"Inquiries without a number", "Sources without a number", "Outlines without a number", "People without a number"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/inquiries", Label: "Inquiries", Icon: "layers"},
		{Href: "/app/contradictions", Label: "Contradictions", Icon: "bolt"},
		{Href: "/app/shelves", Label: "Sources", Icon: "folder"},
		{Href: "/app/outlines", Label: "Outlines", Icon: "list"},
		{Href: "/app/bench", Label: "Bench", Icon: "chart"},
		{Href: "/app/cases", Label: "Test tasks", Icon: "check"},
		{Href: "/app/models", Label: "Models", Icon: "cpu"},
		{Href: "/app/hooks", Label: "Notices", Icon: "mail"},
		{Href: "/app/limits", Label: "Limits and costs", Icon: "card", Min: "manager"},
	},
	About: []string{
		"A headwater is the place where a river begins. Whoever wants to know what is in the water walks upstream, past every fork, until they stand at the spring.",
		"Answers of machines rarely allow that walk. They arrive finished and fluent, and the way back is missing. So people either believe all of it or check all of it again.",
		"Headwater keeps the way back open. A question is split into streams, each stream ends at a source, and every line of the answer carries the numbers of the springs it came from.",
	},
	DocsIntro: "How to ask over the API, write outlines and formulas, and check signed notices.",
	Post:      platform.Post{Title: "Two batteries and one number too many", Summary: "One source says twelve years, the other says eight. Why we stop there instead of choosing for you.", Body: "In our example an invented town thinks about an electric ferry. The shipyard writes that the battery lasts about 12 years. The minutes of the harbour council say 8 years.\n\nIt would be easy to take the average, or the newer text, or whatever sounds more certain. The answer would read well, and nobody would notice that there were two numbers.\n\nHeadwater puts the two sentences side by side, each with its place. A calculation that needs this figure waits. Then a person decides, and writes down why.\n\nThe shipyard wants to sell a ferry. The neighbouring town has had one through real winters. No rule can weigh that, but you can, in ten seconds, if somebody shows you both sentences.\n\nYou can look at the whole example without an account. Open the example report from the first page, and follow a line back to its source."},
}
