// Package moduletest plays the engine for the tests of a module's program.
//
// It asks the program what the engine asks, by the module's own definition, and does for
// it what the engine does: it sends its requests to a stand-in for the vendor, signed,
// and refuses what the engine would refuse. So a test needs no engine, no WebAssembly
// and no account at the vendor.
//
//	func TestFindPerson(t *testing.T) {
//		vendor := http.NewServeMux()
//		vendor.HandleFunc("GET api.tracker.example.com/v1/people", func(w http.ResponseWriter, r *http.Request) {
//			if r.Header.Get("Authorization") != "Bearer adas-token" {
//				w.WriteHeader(http.StatusUnauthorized)
//				return
//			}
//			fmt.Fprint(w, `[{"name":"Ana Torres"},{"name":"Bo Lind"}]`)
//		})
//		engine := moduletest.New(t, "module.yaml", program, vendor)
//		engine.Given["workspace"] = "acme"
//		engine.Agents["ada"] = &moduletest.Agent{Given: module.Values{"token": "adas-token"}}
//
//		got, err := engine.Tool("ada", "find_person", map[string]any{"name": "ana"})
//		if err != nil || got != "Ana Torres" {
//			t.Errorf("it finds %q, %v", got, err)
//		}
//	}
//
// # What came of a question
//
// Each question gives back the program's answer, as the engine would take it, or an
// error:
//
//   - a [*module.Refused], where the program says that a person has to do something;
//   - any other, where it failed, broke the protocol or answered what the engine does
//     not take.
//
// What the engine refuses to do for the program is told to the program, as it is told
// under the engine, and to the test's log. So are the program's own log lines.
//
// # An agent's account
//
// [Engine.Change] has the program change an agent's account in the definition's steps,
// after a look at it, and keeps the engine's record of it in the [Agent]. So a test goes
// through the life of an account from one change to the next:
//
//	ada := &moduletest.Agent{}
//	engine.Agents["ada"] = ada
//	if _, err := engine.Change("ada", "create"); err != nil {
//		t.Fatal(err)
//	}
//	ada.Level = "write"
//	if _, err := engine.Change("ada", "level"); err != nil {
//		t.Fatal(err)
//	}
//	all, err := engine.Accounts() // what the program reads of it now
//
// The engine asks for a change when what a look finds is not what the company wants. Here
// the test does.
//
// Where the definition has trips, the test is the person who goes: [Engine.Trip] is a press
// of the button, and [Engine.TripBack] their way back with what the vendor added to the
// address:
//
//	to, err := engine.Trip("ada", "create")
//	if err != nil || !strings.HasPrefix(to.Send.URL, "https://tracker.example.com/apps/new?") {
//		t.Fatalf("the button leads to %+v, %v", to, err)
//	}
//	if _, err := engine.TripBack("ada", "create", url.Values{"code": {"c-81"}}); err != nil {
//		t.Fatal(err)
//	}
//
// # Several products
//
// A module may have products that a company connects one by one. The first engine plays the
// connection to the module itself, with the account that they share, and [Engine.Product]
// one that rests on it:
//
//	engine := moduletest.New(t, "module.yaml", program, vendor)
//	engine.Given["key"] = "the-key"
//	mail := engine.Product("tracker_mail")
//	mail.Agents["ada"] = &moduletest.Agent{}
//	if _, err := mail.Change("ada", "create"); err != nil {
//		t.Fatal(err)
//	}
//
// An agent that is at several of them is a [module.Beside] at each of the others, so a test
// goes through what becomes of an account that they share.
//
// # A text that a person runs
//
// [Engine.Draw] has the program write the text for a setting with `run`, by what stands in
// [Engine.Given] so far, with the key that the engine made:
//
//	got, err := engine.Draw("anchor")
//	if err != nil || !strings.Contains(got.Text, "BEGIN CERTIFICATE") {
//		t.Fatalf("somebody runs %q, %v", got.Text, err)
//	}
//
// # A call that an administrator allows
//
// [Engine.Plan] is what an agent's call of a tool with `asks` would change. The program is
// asked twice, and a plan that comes out different is an error, as is one that the engine
// would not take or send. [Engine.Allow] plays the administrator's yes: it sends the plan's
// requests to the vendor, and gives what the agent is told of each.
//
//	told, err := engine.Allow("ada", "release", map[string]any{"version": "2.1"})
//	if err != nil || told[0].Outcome != moduletest.Made {
//		t.Errorf("it is not released: %+v, %v", told, err)
//	}
//
// Nobody is asked here, so what an administrator would read is in the plan alone.
//
// A file that the agent gives stands among the arguments as a [File]. The plan's requests come
// back with its content in them, and the vendor gets them like that:
//
//	args := map[string]any{"picture": moduletest.File{Name: "mug.png", Type: "image/png", Bytes: mug}}
//
// Where the definition has `spend`, a plan that spends is held to what the test's company
// lets its agents spend:
//
//	engine.Spend["act_7"] = moduletest.Limits{Currency: "EUR", PerChange: 50_000_000, Daily: 500_000_000}
//
// The program is asked anew for each call. So of two that fit when they are planned, the
// second is refused where the first has left no room for it in the day.
//
// # What an event leaves out
//
// [Engine.Fetch] takes a delivery as the vendor sends it, finds its event, and has the program
// look up the rest where that has `fetch`:
//
//	got, err := engine.Fetch(module.Delivery{Body: []byte(`{"event":"comment.created","comment":{"id":"7"}}`)})
//
// # The company's chat
//
// [Engine.ChatThread] asks what was said in a thread, as an agent that was woken there. The
// rest of `jobs.chat` is the definition's alone, and nothing here plays it.
//
//	got, err := engine.ChatThread("ada", "C-1", "2.0")
//	if err != nil || len(got.Messages) != 3 || got.Messages[0].By != "u-7" {
//		t.Errorf("the thread is %+v, %v", got, err)
//	}
//
// # The company's code
//
// [Engine.CodeChange], [Engine.CodeMerge] and the four beside them ask what the engine asks
// where the definition has `jobs.code_host`, each as one agent:
//
//	got, err := engine.CodeChange("ada", module.CodeChangeQuestion{Repository: "acme/web", Number: 42, Reviews: true})
//	if err != nil || !slices.Contains(got.Approved, "cyd") {
//		t.Errorf("the change stands like this: %+v, %v", got, err)
//	}
//
// # The company's work
//
// [Engine.TrackerProjects] asks which projects there are, where the definition has
// `jobs.tracker: {by: program}`. Any of these that is not in the answer is a problem on the
// connection's page:
//
//	got, err := engine.TrackerProjects("ENG", "OPS")
//	if err != nil || !slices.Equal(got, []string{"ENG"}) {
//		t.Errorf("there are %v, %v", got, err)
//	}
//
// # The company's pages
//
// Where the definition has `jobs.knowledge`, [Engine.SearchPages] searches as an agent, or as
// the company where none is named, [Engine.ListPages] and [Engine.ReadPages] ask for the pages
// of the space that the company's tool skills are in, and [Engine.Spaces] which spaces there
// are:
//
//	got, err := engine.SearchPages("ada", "how do we deploy")
//	if err != nil || len(got) != 1 || got[0].Title != "Deploying" {
//		t.Errorf("it finds %+v, %v", got, err)
//	}
//
// A page that an administrator publishes is found with [Engine.PagesTitled] and written with
// [Engine.WritePage], and a tool skill that has no file any more is found with
// [Engine.PagesLabelled] and taken away with [Engine.DeletePage]:
//
//	there, err := engine.PagesTitled("ENG", "Deploying")
//	...
//	page, err := engine.WritePage(module.KnowledgeWriteQuestion{ID: there[0].ID, Version: there[0].Version,
//		Title: "Deploying", Text: "Tag the release."})
//
// # What a request fetches
//
// A value that is `issued:` is fetched as a request needs it. The kit asks the vendor for it, by
// the request that the definition writes, and signs with what comes until shortly before its
// end. So the test's vendor answers that request too, and A TEST PLAYS ITS NO AS WELL, with the
// vendor's own status and words:
//
//	vendor.HandleFunc("POST api.tracker.example.com/oauth/token", func(w http.ResponseWriter, r *http.Request) {
//		w.WriteHeader(http.StatusBadRequest)
//		fmt.Fprint(w, `{"error":"invalid_client"}`)
//	})
//	_, err := engine.Company(true)
//	if _, is := errors.AsType[*module.Refused](err); !is {
//		t.Errorf("with an app that is gone it says %v", err)
//	}
//
// The program reads a clear no as a 401 that is refused, in place of an answer to its own
// request. A 400 is none by itself: where the definition's `answers:` have no rule for this one,
// the program's request fails, and so does the test.
//
// A no answers the rest of its question, and the next question asks the vendor again. The engine
// remembers one for ten seconds to a minute, so in a test the next question is a later one.
//
// A value that a test gives itself, in [Engine.Given] or in [Agent.Given], is used as it is. No
// such test sees what the vendor says to the fetch.
//
// # What works once
//
// Where such a value of the company's has `next:`, its request uses something up. The kit keeps
// what the next is asked for with, as the engine does:
//
//	engine.Given["refresh_token"] = "rt-1" // what a person pasted, which one request uses up
//	vendor.HandleFunc("POST api.tracker.example.com/oauth/rotate", func(w http.ResponseWriter, r *http.Request) {
//		fmt.Fprint(w, `{"token":"t-1","refresh_token":"rt-2","expires_in":43200}`)
//	})
//
// A test that pastes one again that was used up has made an error, and so has a vendor whose
// answer brings no next one. [Engine.Company] with test is one as well: the form has no test
// where that would use something up.
//
// # Time
//
// The time a program is told is the test's. In a bubble of [testing/synctest] a sleep of
// 80 days is over at once, which is how a credential comes to its end.
//
// # The vendor
//
// Its handler sees a request as the vendor would, with the whole address in r.URL. One
// that panics with [http.ErrAbortHandler] breaks off without an answer. The engine asks
// a vendor again that is busy or down, before it tells the program, and sends a plan's
// request again to one that is busy. Here the handler is asked once, and once more where it
// refuses a request that a fetched value signed.
//
// # What it does not play
//
// The program is run in the test's process. So nothing here holds it to its 64 MiB and
// its time to compute, and what one question leaves in a variable is there for the next,
// where the engine starts the program anew. A request that it sends by another client than
// [module.Run.HTTP] goes out to the real address here, and nowhere from a node.
//
// The rest of the definition is not looked at either. `crewlet module pack` reads it as a
// node does, and `crewlet module try` shows what it makes of a call or of a delivery.
package moduletest
