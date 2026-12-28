package play

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/crewlet/integrations/sdk/go/module"

	"github.com/crewlet/integrations/modules/google_cloud/growth"
)

const (
	// noEdit stands for the edit of a call until there is one.
	noEdit = "edit"

	// opens is how many edits a read opens at the most, where others end the ones before.
	opens = 3
)

func editsOf(app string) string {
	return publisher + "/androidpublisher/v3/applications/" + url.PathEscape(app) + "/edits"
}

// openEdit opens an edit of an app as whoever signs with c.
func openEdit(ctx context.Context, c *http.Client, app string) (string, error) {
	var edit struct {
		ID string `json:"id"`
	}
	if err := growth.Do(ctx, c, http.MethodPost, editsOf(app), map[string]any{}, &edit); err != nil {
		return "", err
	}
	if !growth.IsID(edit.ID) {
		return "", errors.New("opening an edit: Google does not say which one it is")
	}
	return edit.ID, nil
}

// inEdit has do look at an app in an edit, and throws that away.
//
// AN EDIT CAN BE GONE IN THE MIDDLE OF IT, since another one of the same user ends it, and so does
// a commit by anybody. Google does not promise how its answer to do says so. So where that is a
// no, the edit itself is asked for, and do begins again in another one where it is gone.
func inEdit(ctx context.Context, c *http.Client, app string, do func(edit string) error) error {
	for left := opens - 1; ; left-- {
		id, err := openEdit(ctx, c, app)
		if err != nil {
			return err
		}
		at := editsOf(app) + "/" + url.PathEscape(id)
		err = do(id)
		if no(err) && left > 0 && no(growth.Do(ctx, c, http.MethodGet, at, nil, nil)) {
			continue
		}
		// Google drops an edit that nobody uses, so nothing is lost where this fails.
		after, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = growth.Do(after, c, http.MethodDelete, at, nil, nil)
		stop()
		return err
	}
}

// no reports whether Google refused what was asked, and not whoever asked, nor for a while.
func no(err error) bool {
	return growth.Came(err, module.OutcomeGone) || growth.Came(err, module.OutcomeWrong)
}

// before reads what a call changes, as that is now, in this edit where the call is made in one. It
// is nil where there is nothing yet, and seen is false where Google has no way to read it.
func before(ctx context.Context, c *http.Client, call *growth.Call, edit string) (was map[string]any, seen bool, err error) {
	op, is := reads(call.Op)
	if !is {
		return nil, false, nil
	}
	look := growth.Call{Op: op, Path: call.Path}
	if edit != "" {
		look.Path = within(call.Path, edit)
	}
	err = growth.Do(ctx, c, http.MethodGet, look.URL(), nil, &was)
	if growth.Came(err, module.OutcomeGone) {
		return nil, true, nil
	}
	return was, true, err
}

// reads is the method that reads what another one changes: the one with the same address, or that
// of the product whose base plans or purchase options it is about, which have none.
//
// None reads what is about to be made, nor what a batch changes among all products of an app, which
// can be more than fits.
func reads(op growth.Operation) (growth.Operation, bool) {
	at := strings.Replace(op.URL, "/upload/", "/", 1)
	verb := false
	if i := strings.LastIndexByte(at, ':'); i > strings.LastIndexAny(at, "}/") {
		at, verb = at[:i], true
	}
	upload := staged(op) && strings.HasSuffix(at, "}")
	makes := op.Method == http.MethodPost && !verb && !upload
	if makes || verb && strings.HasSuffix(at[:strings.LastIndexByte(at, '/')], "{packageName}") {
		return growth.Operation{}, false
	}
	for _, part := range []string{"/basePlans/{basePlanId}", "/basePlans", "/purchaseOptions"} {
		at = strings.TrimSuffix(at, part)
	}
	all := catalog.Operations()
	// Google spells one address in two ways: onetimeproducts, and oneTimeProducts.
	i := slices.IndexFunc(all, func(one growth.Operation) bool {
		return one.Method == http.MethodGet && one.Class == growth.Read && strings.EqualFold(one.URL, at)
	})
	if i < 0 {
		return growth.Operation{}, false
	}
	return all[i], true
}

// within is what stands in the address of a call that is made in this edit.
func within(path map[string]string, edit string) map[string]string {
	out := map[string]string{"editId": edit}
	for name, v := range path {
		if name != "editId" {
			out[name] = v
		}
	}
	return out
}
