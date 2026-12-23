# Clean control: replay unchanged source

From the TFTest repository root:

```bash
tftest test inputs examples/names
tftest compare examples/names --against examples/names
```

With v0.1.0, both exit 0. Expect five matches in each run, no changed
or removed case and no claim about untested names. A regression reported
here would be a false positive. In the [tighter candidate](README.md),
the same suite catches one changed case.
