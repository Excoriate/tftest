------------------------------- MODULE Outcome -------------------------------
(* One run of a TFTest check over a tree of modules, and its exit code.
   Mapping to the code: verification/README.md. *)
EXTENDS Naturals, FiniteSets, Sequences

CONSTANT Count                     \* modules in the tree, visited in name order

Statuses == {"pass", "fail", "known", "error", "unknown"}
Modules  == 1..Count

VARIABLES
  baseline,      \* the run was given a baseline
  truth,         \* what a check of each module observes; {} is nothing to check
  readable,      \* whether each module's directory can be read
  next,          \* the module to visit; Count + 1 after the last
  visits,        \* what the run recorded for each visited module
  interrupted,
  exit           \* 3 until the run ends
vars == <<baseline, truth, readable, next, visits, interrupted, exit>>

\* "known" is a failure that the baseline records, so it needs a baseline.
Init ==
  /\ baseline \in BOOLEAN
  /\ truth \in [Modules -> SUBSET (IF baseline THEN Statuses ELSE Statuses \ {"known"})]
  /\ readable \in [Modules -> BOOLEAN]
  /\ \A m \in Modules : ~readable[m] => truth[m] = {}   \* nobody can tell; keep one case
  /\ next = 1 /\ visits = <<>> /\ interrupted = FALSE /\ exit = 3

Running == exit = 3 /\ ~interrupted

Visit ==
  /\ Running /\ next <= Count
  /\ visits' = Append(visits, IF readable[next] THEN truth[next] ELSE {"error"})
  /\ next' = next + 1
  /\ UNCHANGED <<baseline, truth, readable, interrupted, exit>>

Interrupt ==
  /\ Running
  /\ interrupted' = TRUE
  /\ UNCHANGED <<baseline, truth, readable, next, visits, exit>>

Checked == {i \in DOMAIN visits : visits[i] # {}}
Observed == UNION {visits[i] : i \in DOMAIN visits}
            \cup (IF interrupted THEN {"error"} ELSE {})
            \cup (IF Checked = {} THEN {"unknown"} ELSE {})
Open == Observed \ {"known"}

ExitCode ==
  IF Open \cap {"fail", "error"} # {} THEN 1
  ELSE IF "unknown" \in Open THEN 2
  ELSE 0

Finish ==
  /\ exit = 3
  /\ interrupted \/ next > Count
  /\ exit' = ExitCode
  /\ UNCHANGED <<baseline, truth, readable, next, visits, interrupted>>

Ended == exit # 3 /\ UNCHANGED vars
Next == Visit \/ Interrupt \/ Finish \/ Ended
Spec == Init /\ [][Next]_vars

------------------------------------------------------------------------------
\* The laws speak of truth and readable, never of what the run recorded.
AllTruth == UNION {truth[m] : m \in Modules}
Complete == ~interrupted /\ \A m \in Modules : readable[m]

UnknownIsNeverAPass == exit = 0 => "unknown" \notin AllTruth
FailureIsNeverAPass == exit = 0 => AllTruth \cap {"fail", "error"} = {}
NothingUnseenPasses == exit = 0 => Complete
NothingCheckedNeverPasses == exit = 0 => AllTruth # {}
FailureBeatsUnknown == (exit # 3 /\ Complete /\ AllTruth \cap {"fail", "error"} # {}) => exit = 1
IncompleteIsOne == (exit # 3 /\ ~Complete) => exit = 1
\* A run that refused everything would satisfy the laws above.
CleanRunPasses ==
  (exit # 3 /\ Complete /\ AllTruth # {} /\ AllTruth \subseteq {"pass", "known"}) => exit = 0
UndecidedIsTwo ==
  (exit # 3 /\ Complete /\ AllTruth \cap {"fail", "error"} = {}
    /\ ("unknown" \in AllTruth \/ AllTruth = {})) => exit = 2

\* Witnesses: each must be reachable, so each "never" must be violated.
NeverGreenWithKnownAndIdle ==
  ~(exit = 0 /\ "known" \in AllTruth /\ \E m \in Modules : truth[m] = {})
=============================================================================
