package up

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/fatih/color"
	"github.com/go-faster/errors"
	pw "github.com/jedib0t/go-pretty/v6/progress"
	"go.uber.org/multierr"

	"github.com/iyear/tdl/core/uploader"
	"github.com/iyear/tdl/pkg/prog"
	"github.com/iyear/tdl/pkg/utils"
)

type progress struct {
	pw       pw.Writer
	trackers sync.Map // map[*iterElem]*pw.Tracker
}

func newProgress(p pw.Writer) *progress {
	return &progress{
		pw: p,
	}
}

func (p *progress) OnAdd(elem uploader.Elem) {
	e := elem.(*iterElem)
	tracker := prog.AppendTracker(p.pw, utils.Byte.FormatBinaryBytes, p.elemString(e), e.file.Size())
	p.trackers.Store(e, tracker)
}

func (p *progress) OnUpload(elem uploader.Elem, state uploader.ProgressState) {
	e := elem.(*iterElem)
	tracker, ok := p.trackers.Load(e)
	if !ok {
		return
	}

	t := tracker.(*pw.Tracker)
	t.UpdateTotal(state.Total)
	// A tracker is done on its own once it reaches its total. Stop one byte
	// short of that and let OnDone finish it, see there.
	t.SetValue(max(min(state.Uploaded, state.Total-1), 0))
	if e.grouped && state.Uploaded >= state.Total {
		// an album is only sent once all of its files were uploaded
		t.UpdateMessage(p.elemString(e) + " (waiting for Telegram)")
	}
}

// OnDone finishes the tracker of elem, as done or as failed.
//
// The tracker is finished here and not when the last byte is uploaded, for
// two reasons. A file is only done once it was sent, and a failure after the
// upload must not read "done!". And the next file starts right after OnDone,
// so the progress writer hardly ever renders without an active tracker: when
// it does and a tracker is added before its next render, it erases the line
// it printed last, which is the "done!" line of this file. With -l 1 that
// used to happen all the time.
func (p *progress) OnDone(elem uploader.Elem, err error) {
	e := elem.(*iterElem)
	tracker, ok := p.trackers.LoadAndDelete(e)
	if !ok {
		return
	}
	t := tracker.(*pw.Tracker)
	if e.grouped {
		t.UpdateMessage(p.elemString(e))
	}

	if err = p.finish(e, err); err != nil {
		p.fail(t, e, err)
		return
	}

	t.SetValue(e.file.Size())
	if !t.IsDone() { // nothing was uploaded, like for an empty file
		t.MarkAsDone()
	}
}

// finish does what is left to do for e after its upload ended with err:
// close its files and, if it went well, keep the volume and remove the source.
func (p *progress) finish(e *iterElem, err error) error {
	if err = multierr.Append(err, e.close()); err != nil {
		if e.group != nil {
			e.group.done(err)
		}
		return err
	}

	path := e.file.path
	if e.group != nil {
		// A RAR volume only exists while it is uploaded. --keep-volumes
		// saves a copy next to the source; if that fails the source must
		// survive --rm, so the part counts as failed.
		var kerr error
		if e.vol != nil && e.group.keep {
			_, kerr = e.vol.WriteFile(filepath.Dir(e.group.source))
		}

		// split file: act only after its last part succeeded
		last := e.group.done(kerr)
		if kerr != nil {
			return errors.Wrap(kerr, "keep volume")
		}
		if !last {
			return nil
		}
		path = e.group.source
	}

	if e.remove {
		if err := os.Remove(path); err != nil {
			return errors.Wrap(err, "remove file")
		}
	}

	return nil
}

func (p *progress) fail(t *pw.Tracker, elem *iterElem, err error) {
	p.pw.Log(color.RedString("%s error: %s", p.elemString(elem), err.Error()))
	t.MarkAsErrored()
}

func (p *progress) elemString(e *iterElem) string {
	return fmt.Sprintf("%s -> %s(%d)", e.file.path, e.to.VisibleName(), e.to.ID())
}
