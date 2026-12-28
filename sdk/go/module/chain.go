package module

// Brought stands in the address or the body of a [PlanWrite]'s Request for an id that an
// earlier write of the plan brings, such as the campaign that a new ad set goes into. of is
// the Name of that write, and a name under its Answer:
//
//	Writes: []module.PlanWrite{
//		{Name: "campaign", To: "create the campaign", As: "company", Request: campaign, Answer: map[string]string{"id": "id"}},
//		{To: "create its ad set", As: "company", Request: adSet}, // with module.Brought("campaign.id") in its body
//	}
//
// The administrator reads {campaign.id} in its place, and the engine writes the id there once
// the vendor has said it. The program is not asked again between the two.
//
// ONLY AN ID GOES THERE: at most 128 letters, digits and "_.:/-", of which the first is a letter
// or a digit. It is written as it is, so put quotes around it where a JSON text needs them.
// Where the answer has none, or several, the engine sends nothing more. So have the Answer point
// at the id that the vendor made, and never at a text that an agent chose, such as a name: it
// would stand in the next request, where nobody has read it.
//
// THIS IS A MARK, as [Secret] is one. It can't be the host of an address or a part of it, and a
// request that the program sends itself can't have it.
func Brought(of string) string { return marked(isBrought, of) }

// brought is a piece of a request that the engine writes an id in the place of.
type brought struct {
	From string `json:"from"`
}
