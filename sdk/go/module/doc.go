// Package module is what the program of a Crewlet module is built on.
//
// A module brings a program for what its definition can't say. The engine starts it for
// one question, such as an agent's call of a tool, does for it what it asks for
// meanwhile, and reads its answer. The program has a handler for each question that the
// definition hands it with `by: program`:
//
//	func main() {
//		module.Serve(module.Program{
//			Company: company,
//			Tools:   map[string]module.Tool{"find_person": findPerson},
//		})
//	}
//
//	func findPerson(ctx context.Context, run *module.Run, q module.ToolQuestion) (any, error) {
//		var args struct {
//			Name string `json:"name"`
//		}
//		if err := json.Unmarshal(q.Args, &args); err != nil {
//			return nil, err
//		}
//		return tracker.New(run.HTTP("company")).People(ctx, args.Name)
//	}
//
// # A call that an administrator allows
//
// A tool that has `asks` in the definition spends money, reaches customers or manages the
// account. Its handler stands in [Program.Plans] and changes nothing. It looks, and answers
// what the call would change and the requests that do it. The engine shows that to an
// administrator, and sends the requests itself once they allow it:
//
//	func release(ctx context.Context, run *module.Run, q module.PlanQuestion) (module.PlanAnswer, error) {
//		v, err := waiting(ctx, run.HTTP("company"), q.Args)
//		if err != nil {
//			return module.PlanAnswer{}, err
//		}
//		req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.URL+"/release", nil)
//		if err != nil {
//			return module.PlanAnswer{}, err
//		}
//		return module.PlanAnswer{
//			Class:   module.ClassPublic,
//			To:      "release version " + v.Number + " to everyone",
//			Changes: []module.PlanChange{{About: "Version " + v.Number, Fields: []module.PlanField{{Name: "state", Before: v.State, After: "On sale"}}}},
//			Writes:  []module.PlanWrite{{As: "company", Request: req}},
//		}, nil
//	}
//
// It is asked again before anything is sent, and has to answer the same: see [PlanAnswer].
//
// The agent can give it a file, such as a screenshot. The program learns what that is
// ([File]) and never has its content: a request of the plan says where it goes ([FileBytes],
// [Multipart]).
//
// A request can need an id that only an earlier one brings, such as the campaign that a new ad
// set goes into ([Brought]). And where the vendor has drafts, a plan can be done whole or not at
// all ([PlanAnswer.Staged]).
//
// A plan that spends says how much ([Money]), and the engine holds it to what the company
// lets the account spend. Nobody is asked about one that goes past that.
//
// # What only a person does at the vendor
//
// Some vendors have a person make an agent's app, or let it in, on their own pages. The
// definition has the way there and back under `agent.access.trips`, and a step that waits
// for it says so ([Waits]). [Program.Trip] then answers where the button on the agent's row
// leads, and [Program.TripBack] keeps what the person comes back with:
//
//	func trip(_ context.Context, _ *module.Run, q module.TripQuestion) (module.TripAnswer, error) {
//		if q.Agent.Settings.Has("token") {
//			return module.TripAnswer{}, &module.Refused{Said: q.Agent.Name + " has an app already."}
//		}
//		manifest, err := json.Marshal(tracker.App{Name: q.Agent.Name, Back: q.Back, Events: q.Webhook})
//		return module.TripAnswer{Send: &module.Form{
//			URL:    "https://tracker.example.com/apps/new?state=" + q.State,
//			Fields: map[string]string{"manifest": string(manifest)},
//		}}, err
//	}
//
//	func tripBack(ctx context.Context, run *module.Run, q module.TripBackQuestion) (module.TripBackAnswer, error) {
//		ctx, token := module.Keep(ctx, "agent.token", "token")
//		if err := tracker.New(run.HTTP(module.Nobody)).Convert(ctx, q.Query["code"]); err != nil {
//			return module.TripBackAnswer{}, err
//		}
//		return module.TripBackAnswer{}, token.Err()
//	}
//
// # The webhook
//
// Where the app lets a program set its webhook, the definition says `register: {by: program}`,
// and [Program.Webhook] sees to it that the app sends its events to the address in the
// question. It is asked again and again, so it looks for the webhook first. Many apps make
// the secret that proves the events, and show it once, in the answer to the request that
// makes the webhook. The definition then has it under `keeps` (`secret: true, by: program`),
// and that request keeps it:
//
//	func webhook(ctx context.Context, run *module.Run, q module.WebhookQuestion) (module.WebhookAnswer, error) {
//		api := tracker.New(run.HTTP("company"))
//		hook, err := api.WebhookAt(ctx, q.Address)
//		if err != nil || hook != nil && q.Company.Has("hook_secret") {
//			return module.WebhookAnswer{}, err
//		}
//		// A test only looks: it says what it finds. With module.WantGone the webhook is deleted.
//		if hook != nil { // Nobody kept its secret, and the app won't show it again.
//			if err := api.DeleteWebhook(ctx, hook.ID); err != nil {
//				return module.WebhookAnswer{}, err
//			}
//		}
//		ctx, secret := module.Keep(ctx, "company.hook_secret", "webhook.secret")
//		if err := api.AddWebhook(ctx, q.Address); err != nil {
//			return module.WebhookAnswer{}, err
//		}
//		return module.WebhookAnswer{}, secret.Err()
//	}
//
// Where the engine makes the secret (`make`), the request says it to the app with [Secret].
//
// # What an event leaves out
//
// Where the vendor tells that a comment was written and not what it says, the event has
// `fetch: {by: program}` in the definition, and [Program.Fetch] looks up the rest. What the
// event then wakes, shows and links to can be read from `fetched.<path>`.
//
// # The company's chat
//
// An app that the company's people and agents talk in says so under `jobs.chat`, and its
// events where each message stands. Most of that needs no program. One that can read what was
// said before in a thread has [Program.ChatThread], and an agent that is woken there is shown
// it.
//
// # Several products
//
// An app may have products that a company connects one by one, each with settings, agents
// and tools of its own, and with one account of the company's for all of them. The definition
// names them under `products`, each has a definition of its own (products/<name>.yaml), and
// their programs stand in [Program.Products]:
//
//	module.Serve(module.Program{
//		Company:  company,
//		Products: map[string]module.Program{"tracker_mail": {Accounts: accounts, Change: change}},
//	})
//
// A question about one has what the company gave for that account in [Question.Base]. Where
// an agent has one account for several of them, [Member.Beside] says where else it is.
//
// # The company's code
//
// An app that has the company's repositories says so under `jobs.code_host`, and its program
// has every handler of [Program.Code]: how a pull request stands, what its branch requires
// and what was reported, and the merge. It says how things stand, and what follows from that
// is the engine's to decide.
//
// # The company's work
//
// An app that keeps work says so under `jobs.tracker`, with the address of an item for links to
// it, and the company chooses it as its tracker or doesn't. A program that can say which
// projects there are has [Program.TrackerProjects]: a key with a typo in it, on a unit of the
// company's, is then said to somebody.
//
// # The company's pages
//
// A wiki says so under `jobs.knowledge`, and the company chooses it as its knowledge base or
// doesn't. Its program has every handler of [Program.Knowledge]: a search, which an agent makes
// with its own account where it has one, the pages of the space that the company's tool skills
// are in, as Markdown, and the pages that an administrator publishes from a folder, which are
// written and taken away with the company's account.
//
// # What a program can reach
//
// It is a WebAssembly command for WASI preview 1, which Go builds by itself:
//
//	GOOS=wasip1 GOARCH=wasm go build -trimpath -ldflags="-s -w" -o module.wasm .
//
// It has no socket, no file and no variable. [Run.HTTP] is its one way out: the engine
// sends its requests to the definition's hosts, and signs them.
//
// It has 64 MiB of memory, and for one question ten seconds of its own, or a tenth of the
// time until [Question.Until] where that is more. The time it waits for the engine is not
// counted. The time it sleeps is.
//
// # Secrets
//
// NO PROGRAM IS GIVEN A SECRET. In a question one reads true, and in a vendor's answer
// "[withheld]". A request that makes one, such as an agent's token, says where its answer
// has it, and the engine keeps it ([Keep]). A body that has to hold one holds a mark in
// its place ([Secret]).
//
// # What a handler returns
//
//   - An answer, whose words are shown to people as the app's own.
//   - A [*Refused] as its error, where a person has to do something first.
//   - Any other error, which is a fault. The engine says that the module's program
//     failed, and shows the error's text beside that.
//
// Its context ends a little before the engine waits no longer. It answers with what it
// has by then, or says what took so long.
//
// Package moduletest plays the engine for a program's own tests.
package module
