package module

// DrawQuestion asks for the text that a person runs at the vendor with their own rights, such
// as a script that has it trust a key of the company's. The definition has it under `run` in
// one of the company's settings, and what the text prints answers that setting.
//
// IT IS ASKED WHILE THE PERSON TYPES, before anything is saved. So the program may send no
// request for it, and [Question.Company] has only what `run.from` names: an answer that is
// not there yet is left out, and of the key only its public half is told, as in
// `q.Company.Text("authority.certificate")`.
//
// A [*Refused] says what the person has to do first.
type DrawQuestion struct {
	Question

	// Setting is the setting that the text is for.
	Setting string `json:"setting"`
}

// DrawAnswer is the text.
type DrawAnswer struct {
	// Text is all of it, 64 KiB at the most. SOMEBODY RUNS IT AS IT IS, so it does no harm
	// when it runs twice, and prints what the setting asks for at its end. One with a private
	// key in it, or with a character that nobody can see, is not taken.
	Text string `json:"text,omitempty"`
}
