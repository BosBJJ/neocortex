package vocab

import "strings"

// stop holds everyday words and lecture filler that never start or end a term.
var stop = func() map[string]bool {
	words := `
a about above after again against all almost also although always am among an and another any anyone anything are
aren around as at away back be became because become becomes been before being below best better between both but by
came can cannot could couldn did didn do does doesn doing don done down during each either else enough etc even ever
every everyone everything few first for from further get gets getting give given gives go goes going gone good got
had hadn has hasn have haven having he her here hers herself him himself his how however i if in instead into is isn
it its itself just keep know known last least less let lets like likely little lot lots made make makes many may maybe
me might more most mostly much must my myself near need needs never new next no nor not nothing now of off often on
once one only onto or other others otherwise our ours ourselves out over own per perhaps put quite rather re really
right said same say says see seem seems seen several shall she should shouldn show shows since so some something
sometimes soon still such sure take takes than that the their theirs them themselves then there these they thing
things think this those though through thus to together too took toward towards try two under unless until up upon
us use used uses using usually very via want wants was wasn way ways we well went were weren what whatever when
where whether which while who whom whose why will with within without won would wouldn yes yet you your yours
yourself yourselves ll ve s t d m
zero three four five six seven eight nine ten hundred thousand
first second third fourth fifth
today tomorrow yesterday week weeks monday tuesday wednesday thursday friday saturday sunday
https http www com org edu net html pdf
`
	return wordSet(words)
}()

// filler holds lecture words that are never a term on their own and can't
// make up both ends of a phrase, but are fine next to a real word
// ("critical section", "page table", "class hierarchy").
var filler = wordSet(`
lecture lectures slide slides page pages example examples e g eg ie i e note notes class classes course courses
student students professor prof ta tas ca cas question questions answer answers quiz homework hw assignment
assignments due reading readings chapter chapters section sections part parts topic topics review recap overview
agenda outline summary intro introduction todo okay ok yeah great nice cool important basically actually simply
`)

func wordSet(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// IsCommonWord reports whether a lower-case word is an everyday word or
// lecture filler ("the", "did", "notes", "lecture") rather than content.
func IsCommonWord(w string) bool { return stop[w] || filler[w] }
