package native

import (
	"context"
	"path/filepath"

	"github.com/Excoriate/tftest/internal/caseinfo"
	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

// Verify asks the offline evaluator and the engine about every case and compares
// their verdicts, not the suite's expectations: both can agree that a case is
// wrong. PASS means they agree, ERROR that they disagree and UNKNOWN that either
// one is undecided. Rejection messages are not compared.
func Verify(ctx context.Context, dir string, s contract.Suite, engine Engine) []diagnostic.Result {
	verdicts := contract.Suite{Cases: make([]contract.Case, len(s.Cases))}
	for i, c := range s.Cases {
		c.Message = ""
		verdicts.Cases[i] = c
	}
	// Refuse values the engine cannot be given before starting it.
	_, doubts, err := generate(verdicts)
	if err != nil {
		return planError("generate", err.Error())
	}
	box, issues := isolate(dir, verdicts, engine)
	if box == nil {
		return issues
	}
	defer box.remove()
	if err := settle(box.module, doubts); err != nil {
		return planError("generate", err.Error())
	}
	results := contract.TestInputs(box.module, verdicts)
	for i, c := range verdicts.Cases {
		if results[i].Status != diagnostic.Unknown && len(caseinfo.MissingInputs(box.module, c)) == 0 {
			if issues = box.init(ctx); len(issues) > 0 {
				return issues
			}
			break
		}
	}
	for i, offline := range results {
		if offline.Range.Filename != "" {
			offline.Range.Filename = disk.Join(dir, filepath.Base(offline.Range.Filename))
		}
		results[i] = box.compare(ctx, verdicts.Cases[i], offline, s.Cases[i].Message != "")
	}
	return results
}

// compare turns one offline result into the result of the comparison.
func (b *sandbox) compare(ctx context.Context, c contract.Case, offline diagnostic.Result, hasMessage bool) diagnostic.Result {
	report := func(status diagnostic.Status, code, message string) diagnostic.Result {
		return diagnostic.New(status, code, offline.Subject, message, offline.Range)
	}
	if offline.Status == diagnostic.Unknown {
		return offline
	}
	name := string(b.engine)
	accepts := c.Accept == (offline.Status == diagnostic.Pass)
	refused := offline.Status == diagnostic.Error
	if refused {
		accepts = true // no verdict to confirm: ask both questions
	}
	if missing := caseinfo.MissingInputs(b.module, c); len(missing) > 0 {
		if refused {
			return offline
		}
		return report(diagnostic.Unknown, "engine", "offline "+verb(accepts)+"s this value; not run: "+needs(b.engine, missing))
	}
	// Only a passing run is a verdict. A failed run can have any cause, so a
	// different verdict needs a second run that passes with the opposite outcome.
	for _, question := range []bool{accepts, !accepts} {
		c.Accept = question
		src, _, err := generate(contract.Suite{Cases: []contract.Case{c}}) // Verify settled the doubts
		if err != nil {
			return report(diagnostic.Error, "generate", "Cannot generate the native test.")
		}
		engine := b.test(ctx, src, 1)[0]
		if ctx.Err() != nil {
			return report(diagnostic.Unknown, "engine", name+" did not finish")
		}
		if engine.Code == protocolCode || engine.Code == "isolation" {
			return report(engine.Status, engine.Code, engine.Message)
		}
		if engine.Status != diagnostic.Pass {
			continue
		}
		switch {
		case refused:
			return report(diagnostic.Error, "disagree", "offline cannot run this case; "+name+" "+verb(question)+"s it")
		case question != accepts:
			return report(diagnostic.Error, "disagree", "offline "+verb(accepts)+"s this value; "+name+" "+verb(question)+"s it")
		}
		message := "offline and " + name + " both " + verb(question) + " this value"
		if hasMessage {
			message += "; message text not compared"
		}
		return report(diagnostic.Pass, "agree", message)
	}
	if refused {
		return offline
	}
	message := "offline " + verb(accepts) + "s this value; " + name + " could not run it either way"
	// The same case judged as older engines do says whether that can be why.
	older := *b.module
	older.OlderEngines = true
	if r, _ := contract.Evaluate(&older, c); r.Status == diagnostic.Unknown {
		message += ". Possible cause: versions before Terraform 1.12 and OpenTofu 1.10 refuse && or || beside a null or failed operand. " +
			"To find such rules offline, run tftest test inputs with --older-engines"
	}
	return report(diagnostic.Unknown, "engine", message)
}

func verb(accepts bool) string {
	if accepts {
		return "accept"
	}
	return "reject"
}
