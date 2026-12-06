--------------------------- MODULE SolverContract ---------------------------
(* Copyright 2026 NVIDIA CORPORATION                                    *)
(* SPDX-License-Identifier: Apache-2.0                                  *)
EXTENDS Naturals, FiniteSets, Sequences, TLC

CONSTANTS Scenario, Budget, Mutation
Tasks == {"p", "q", "a", "b", "c", "d"}
Victims == {"a", "b", "c", "d"}
Slots == 1..6
Jobs == {"gang", "reservation", "other"}
Job(t) == CASE t \in {"a", "b"} -> "gang"
             [] t = "c" -> "reservation" [] OTHER -> "other"
Rank(j) == CASE j = "gang" -> 1 [] j = "reservation" -> 3 [] OTHER -> 8
FrozenRanks == [j \in Jobs |-> Rank(j)]
Node(s) == CASE s \in {1,4} -> "n1" [] s \in {2,5} -> "n2" [] OTHER -> "n3"
Device(s) == IF s = 4 THEN "gpu1" ELSE "gpu0"
NUMA(s) == IF s = 5 THEN "zone1" ELSE "zone0"
(* A slot denotes the full node/device/NUMA allocation identity. *)
Identity(s) == <<Node(s), Device(s), NUMA(s)>>
Base == [t \in Tasks |-> CASE t = "a" -> 1 [] t = "b" -> 2
                       [] t = "c" -> 3 [] t = "d" -> IF Scenario = "Elastic" THEN 0 ELSE 6
                       [] t = "p" -> CASE Scenario = "Resize" -> 1 [] Scenario = "Elastic" -> 6 [] OTHER -> 0
                       [] OTHER -> 0]
Required == IF Scenario = "Resize" THEN {} ELSE IF Scenario = "Elastic" THEN {"q"} ELSE {"p", "q"}
Capacity(s) == IF Scenario = "Resize" /\ s = 1 THEN 2 ELSE 1
Demand(t, grown) == IF Scenario = "Resize" /\ t = "p" /\ grown THEN 2 ELSE 1
Load(m, grown, s) == Cardinality({t \in Tasks : m[t] = s}) +
                      IF Scenario = "Resize" /\ grown /\ m["p"] = s THEN 1 ELSE 0
Ledger(m, grown) == [s \in Slots |-> Load(m, grown, s)]
(* Retained Fit is an explicit contract here: known allocation identities,
   capacity, and an example task/node policy. Real specialized plugins remain
   separate obligations, not consequences of this bounded abstraction. *)
Allowed(t, s) == t # "q" \/ Node(s) # "n3"
Fit(m, grown, t, s) == s \in Slots /\ Allowed(t,s) /\
    Load([m EXCEPT ![t] = s], grown, s) <= Capacity(s)
Batch == {"a", "b"}
Plan(k) == [t \in Tasks |-> CASE t = "p" -> IF Scenario = "Elastic" THEN 6 ELSE 1
                  [] t = "q" -> IF Scenario = "Resize" THEN 0 ELSE IF Scenario = "Elastic" THEN 1 ELSE 2
                  [] t = "a" -> IF Scenario = "SimulationFailure" /\ k = "Reject" THEN 6 ELSE IF k = "B" \/ Scenario = "Relocation" THEN 3 ELSE 4
                  [] t = "b" -> IF Scenario = "Elastic" THEN 2 ELSE 5
                  [] t = "c" -> IF k = "B" \/ Scenario = "Relocation" THEN 4 ELSE 3
                  [] OTHER -> Base[t]]
Selected(k) == IF k = "B" \/ Scenario = "Relocation" THEN Batch \cup {"c"} ELSE Batch
Policy(k) == k # "Reject" /\ Scenario # "Failure" /\
    ~(Scenario \in {"Protected", "ProtectedOnly"} /\ k = "B") /\
    ~(Scenario = "ProtectedOnly" /\ k = "A")
Candidates == <<"Reject", "A", "B">>
(* Restricted retained undo contract for these plans: restoring a running task
   to the identical node/device/NUMA identity cancels its eviction and restores
   its original status. Non-cancelled same-place restarts are outside this module;
   QualityOrdering models actual eviction sets independently of placement. *)
InitialRunning == {"a", "b"}
(* c and d are existing reservations, not running pods. *)
Moved(m) == {t \in Victims : Base[t] # 0 /\ m[t] # 0 /\ Identity(Base[t]) # Identity(m[t])}
Affected(m) == {t \in Victims : m[t] # Base[t]}
(* Original victim node versus ANY selected root's FINAL node. Resize uses p's
   existing selected node. This is node association, not exact resource flow. *)
RootTasks == IF Scenario = "Resize" THEN {"p"} ELSE Required
RootNodes(m) == {Node(m[t]) : t \in {r \in RootTasks : m[r] # 0}}
Direct(m) == {t \in Affected(m) : Base[t] # 0 /\ Node(Base[t]) \in RootNodes(m)}
Secondary(m) == Affected(m) \ Direct(m)
Disrupted(m) == {Job(t) : t \in Secondary(m)}
Evicted(m) == {t \in InitialRunning : m[t] # Base[t]}
(* Actual victim queue pop/batch ordinal, frozen separately from job rank.
   Both gang members share one batch; only affected direct members add it. *)
BatchOrdinal(t) == CASE t \in Batch -> 0 [] t = "c" -> 1 [] OTHER -> 2
DirectBatches(m) == SelectSeq(<<2,1,0>>, LAMBDA r: \E t \in Direct(m): BatchOrdinal(t) = r)
RanksDescending(js) == SelectSeq(<<8,3,1>>, LAMBDA r: \E j \in js : Rank(j) = r)
Score(m) == <<DirectBatches(m),
    <<Cardinality(Disrupted(m)), Cardinality(Evicted(m) \cap Secondary(m)),
      Cardinality(Moved(m) \cap Secondary(m)), RanksDescending(Disrupted(m))>>>>
LexSeq(a,b) == \E i \in 1..Len(a) : i <= Len(b) /\ a[i] < b[i] /\
                  \A j \in 1..(i-1) : a[j] = b[j]
RanksLess(a,b) == LexSeq(a,b) \/
    (Len(a) < Len(b) /\ \A i \in 1..Len(a) : a[i] = b[i])
SecondaryLess(a,b) == (\E i \in 1..3 : a[i] < b[i] /\ \A j \in 1..(i-1) : a[j] = b[j])
              \/ ((\A i \in 1..3 : a[i] = b[i]) /\ RanksLess(a[4],b[4]))
Better(a,b) == RanksLess(a[1],b[1]) \/ (a[1] = b[1] /\ SecondaryLess(a[2],b[2]))
Reported(m) == IF Mutation = "omit-relocation" THEN [Score(m) EXCEPT ![2][3] = 0] ELSE Score(m)
TreeNodes == {"root", "pair", "left", "right", "spare"}
Children(g) == CASE g = "root" -> {"pair", "spare"}
                  [] g = "pair" -> {"left", "right"} [] OTHER -> {}
Minimum(g) == IF g = "pair" THEN 2 ELSE 1
Members(g) == CASE g = "left" -> {"p"} [] g = "right" -> {"q"} [] OTHER -> {}
RECURSIVE Satisfied(_, _)
Satisfied(m,g) == IF Children(g) = {}
    THEN Cardinality({t \in Members(g) : m[t] # 0}) >= Minimum(g)
    ELSE Cardinality({h \in Children(g) : Satisfied(m,h)}) >= Minimum(g)
Gang(m) == Satisfied(m,"root")
Active(m) == Cardinality({t \in {"p","q"} : m[t] # 0})

VARIABLES phase, owner, pos, current, placement, ledger, grown, remaining,
          selected, batchHistory, validated, best, accepted, outcome, ranks,
          undoOK, rollbackDone, external, sawFallback, sawRejected, sawRestored, released
vars == <<phase, owner, pos, current, placement, ledger, grown, remaining,
          selected, batchHistory, validated, best, accepted, outcome, ranks,
          undoOK, rollbackDone, external, sawFallback, sawRejected, sawRestored, released>>
EmptyBest == [exists |-> FALSE, map |-> Base, victims |-> {}, score |-> Score(Base), policy |-> FALSE]
Init == /\ phase = "Choose" /\ owner = "None" /\ pos = 1 /\ current = "Reject"
        /\ placement = Base /\ ledger = Ledger(Base,FALSE) /\ grown = FALSE
        /\ remaining = {} /\ selected = {} /\ batchHistory = <<>> /\ validated = FALSE
        /\ best = EmptyBest /\ accepted = {} /\ outcome = "Searching" /\ ranks = FrozenRanks
        /\ undoOK = TRUE /\ rollbackDone = FALSE /\ external = {}
        /\ sawFallback = FALSE /\ sawRejected = FALSE /\ sawRestored = FALSE /\ released = FALSE

BeginCandidate == /\ phase = "Choose" /\ pos <= Budget /\ pos <= Len(Candidates)
    /\ current' = Candidates[pos] /\ owner' = "Solver" /\ phase' = "Evict"
    /\ selected' = (IF Mutation = "split-batch" THEN {"a"} ELSE Selected(Candidates[pos]))
    /\ batchHistory' = <<>> /\ validated' = FALSE /\ rollbackDone' = FALSE
    /\ sawFallback' = (sawFallback \/ pos > 1)
    /\ UNCHANGED <<pos,placement,ledger,grown,remaining,best,accepted,outcome,ranks,undoOK,external,sawRejected,sawRestored,released>>

EvictBatch == /\ phase = "Evict"
    /\ LET m == [t \in Tasks |-> IF t \in selected THEN 0 ELSE placement[t]]
       IN /\ placement' = m /\ ledger' = Ledger(m,grown)
    /\ batchHistory' = <<selected>> /\ phase' = "Place"
    /\ remaining' = Required \cup {t \in selected : Plan(current)[t] # 0}
    /\ UNCHANGED <<owner,pos,current,grown,selected,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>

PlaceOne == /\ phase = "Place" /\ remaining # {}
    /\ \E t \in remaining :
       LET s == Plan(current)[t]
           drop == Mutation = "drop-required" /\ t = "q"
       IN /\ Fit(placement,grown,t,s)
          /\ placement' = (IF drop THEN placement ELSE [placement EXCEPT ![t] = s])
          /\ ledger' = (IF drop THEN ledger ELSE [ledger EXCEPT ![s] = @ + Demand(t,grown)])
          /\ remaining' = remaining \ {t}
          /\ sawRestored' = (sawRestored \/ t \in Victims)
    /\ UNCHANGED <<phase,owner,pos,current,grown,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,released>>

FinishPlacement == /\ phase = "Place" /\ remaining = {}
    /\ (IF Scenario = "Resize"
       THEN /\ Load(placement,TRUE,1) <= Capacity(1) /\ grown' = TRUE
            /\ ledger' = [ledger EXCEPT ![1] = @ + 1]
       ELSE UNCHANGED <<grown,ledger>>)
    /\ phase' = "Validate"
    /\ UNCHANGED <<owner,pos,current,placement,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>

Validate == /\ phase = "Validate"
    /\ LET ok == Policy(current) \/ Mutation = "ignore-validator" \/
                  (Mutation = "ignore-protection" /\ Scenario = "ProtectedOnly" /\ current = "B")
           replace == ~best.exists \/ (IF Mutation = "wrong-quality"
                         THEN Better(best.score,Reported(placement))
                         ELSE Better(Reported(placement),best.score))
       IN /\ validated' = ok
          /\ accepted' = (IF ok THEN accepted \cup {placement} ELSE accepted)
          /\ best' = (IF ok /\ replace
                     THEN [exists |-> TRUE, map |-> placement, victims |-> selected,
                           score |-> Reported(placement), policy |-> Policy(current)] ELSE best)
    /\ sawRejected' = (sawRejected \/ ~Policy(current))
    /\ phase' = "Undo"
    /\ UNCHANGED <<owner,pos,current,placement,ledger,grown,remaining,selected,batchHistory,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRestored,released>>

Undo == /\ phase = "Undo"
    /\ placement' = (IF Mutation = "bad-rollback" THEN placement ELSE Base)
    /\ ledger' = Ledger(Base,FALSE) /\ grown' = FALSE /\ owner' = "None"
    /\ rollbackDone' = TRUE /\ phase' = "Choose" /\ pos' = pos + 1
    /\ UNCHANGED <<current,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,external,sawFallback,sawRejected,sawRestored,released>>

(* Budget exhaustion is Unknown, never an infeasibility proof. At least one
   candidate is attempted (the abstract minimum job allowance). *)
FinishSearch == /\ phase = "Choose" /\ pos > 1
    /\ (pos > Budget \/ pos > Len(Candidates) \/ Mutation = "premature-stop")
    /\ (IF best.exists
       THEN /\ placement' = best.map /\ ledger' = Ledger(best.map,Scenario = "Resize")
            /\ grown' = (Scenario = "Resize") /\ owner' = "Caller" /\ outcome' = "Success"
       ELSE /\ UNCHANGED <<placement,ledger,grown>>
            /\ owner' = (IF Mutation = "leak" THEN "Solver" ELSE "None")
            /\ outcome' = "Unknown")
    /\ phase' = "Returned" /\ rollbackDone' = FALSE
    /\ UNCHANGED <<pos,current,remaining,selected,batchHistory,validated,best,accepted,ranks,undoOK,external,sawFallback,sawRejected,sawRestored,released>>

CallerDiscard == /\ phase = "Returned" /\ owner = "Caller"
    /\ placement' = Base /\ ledger' = Ledger(Base,FALSE) /\ grown' = FALSE
    /\ phase' = "Done" /\ owner' = "None" /\ rollbackDone' = TRUE
    /\ UNCHANGED <<pos,current,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,external,sawFallback,sawRejected,sawRestored,released>>

BeginCommit == /\ phase = "Returned" /\ owner = "Caller" /\ phase' = "Commit"
    /\ UNCHANGED <<owner,pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>
ExternalStep == /\ phase = "Commit"
    /\ \E t \in Tasks \ external : external' = external \cup {t}
    /\ UNCHANGED <<phase,owner,pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,sawFallback,sawRejected,sawRestored,released>>
EndCommit == /\ phase = "Commit" /\ phase' = "Done" /\ owner' = "None"
    /\ outcome' = (IF external = Tasks THEN "Committed" ELSE "RecoveryFailure")
    /\ UNCHANGED <<pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>
UndoFailure == /\ phase = "Undo" /\ undoOK' = FALSE /\ phase' = "Done"
    /\ outcome' = "RecoveryFailure" /\ owner' = "Recovery"
    /\ UNCHANGED <<pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,ranks,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>
Release == /\ phase = "Commit" /\ external = Tasks /\ ~released /\ released' = TRUE
    /\ UNCHANGED <<phase,owner,pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored>>
AbortSimulation == /\ phase = "Place" /\ remaining # {}
    /\ (\E t \in remaining : ~Fit(placement,grown,t,Plan(current)[t]))
    /\ phase' = "Undo"
    /\ UNCHANGED <<owner,pos,current,placement,ledger,grown,remaining,selected,batchHistory,validated,best,accepted,outcome,ranks,undoOK,rollbackDone,external,sawFallback,sawRejected,sawRestored,released>>
Next == AbortSimulation \/ Release \/ BeginCandidate \/ EvictBatch \/ PlaceOne \/ FinishPlacement \/ Validate \/ Undo \/
        FinishSearch \/ CallerDiscard \/ BeginCommit \/ ExternalStep \/ EndCommit \/ UndoFailure
Spec == Init /\ [][Next]_vars
(* One fixed successful fixture only. Assumptions: caller commits, every undo
   succeeds, external operations finish successfully, resources release, and
   enabled transitions recur. There is no fairness claim for arbitrary searches. *)
ProgressNext == AbortSimulation \/ BeginCandidate \/ EvictBatch \/ PlaceOne \/ FinishPlacement \/ Validate \/ Undo \/
    FinishSearch \/ BeginCommit \/ ExternalStep \/ Release \/
    (EndCommit /\ external = Tasks /\ released)
FairProgressSpec == Init /\ [][ProgressNext]_vars /\ WF_vars(ProgressNext)
EventuallyScheduled == <>(phase = "Done" /\ outcome = "Committed" /\ released)

TypeOK == /\ placement \in [Tasks -> 0..6] /\ ledger \in [Slots -> Nat]
          /\ phase \in {"Choose","Evict","Place","Validate","Undo","Returned","Commit","Done"}
          /\ outcome \in {"Searching","Success","Unknown","Committed","RecoveryFailure"}
          /\ owner \in {"None","Solver","Caller","Recovery"}
          /\ current \in {"Reject","A","B"} /\ remaining \subseteq Tasks
          /\ selected \subseteq Victims /\ batchHistory \in Seq(SUBSET Victims)
          /\ validated \in BOOLEAN /\ grown \in BOOLEAN /\ released \in BOOLEAN
          /\ undoOK \in BOOLEAN /\ rollbackDone \in BOOLEAN
          /\ sawFallback \in BOOLEAN /\ sawRejected \in BOOLEAN /\ sawRestored \in BOOLEAN
          /\ ranks \in [Jobs -> Nat] /\ accepted \subseteq [Tasks -> 0..6]
          /\ best.exists \in BOOLEAN /\ best.map \in [Tasks -> 0..6]
          /\ best.victims \subseteq Victims /\ best.policy \in BOOLEAN
          /\ Len(best.score) = 2 /\ best.score[1] \in Seq(0..2)
          /\ Len(best.score[2]) = 4 /\ (\A i \in 1..3 : best.score[2][i] \in Nat)
          /\ best.score[2][4] \in Seq({1,3,8})
          /\ external \subseteq Tasks /\ pos \in 1..4
Accounting == ledger = Ledger(placement,grown)
CapacitySafe == \A s \in Slots : ledger[s] <= Capacity(s)
KnownIdentities == \A t \in Tasks : placement[t] = 0 \/ Allowed(t,placement[t])
FrozenVictimRanks == ranks = FrozenRanks
VictimBatchIntegrity == \A i \in 1..Len(batchHistory) :
    batchHistory[i] \cap Batch = {} \/ Batch \subseteq batchHistory[i]
NoStatementOnFailure == phase = "Returned" /\ outcome # "Success" => owner = "None"
Ownership == /\ (phase = "Returned" /\ outcome = "Success" => owner = "Caller")
             /\ (phase \in {"Evict","Place","Validate","Undo"} => owner = "Solver")
CleanRollback == rollbackDone /\ undoOK => placement = Base /\ ledger = Ledger(Base,FALSE) /\ ~grown
Admission == phase = "Returned" /\ outcome = "Success" /\ Scenario # "Resize" =>
    /\ \A t \in Required : placement[t] # 0
    /\ Gang(placement) /\ Active(placement) > Active(Base)
Resize == phase = "Returned" /\ outcome = "Success" /\ Scenario = "Resize" =>
    grown /\ placement["p"] = Base["p"] /\ Active(placement) = Active(Base)
ValidatorAccepted == phase = "Returned" /\ outcome = "Success" => best.policy
ProtectedVictims == phase = "Returned" /\ outcome = "Success" /\ Scenario \in {"Protected", "ProtectedOnly"} => "c" \notin best.victims
ScoreCorrect == best.exists => best.score = Score(best.map)
(* Extra diagnostic for this illustrative best-seen search only, not a
   normative optimality obligation for replacement heuristics. *)
QualityNoWorse == phase = "Returned" /\ outcome = "Success" =>
    \A m \in accepted : ~Better(Score(m),Score(placement))
BaselineCovered == Scenario \notin {"Failure", "ProtectedOnly"} /\ Budget >= 2 /\ phase = "Returned" => outcome = "Success"
BaselineQuality == Scenario \notin {"Failure", "ProtectedOnly"} /\ Budget >= 2 /\ phase = "Returned" /\ outcome = "Success" =>
    ~Better(Score(Plan("A")),Score(placement))
NoSimulationFailureWitness == ~(Scenario = "SimulationFailure" /\ phase = "Undo" /\ remaining # {})
NoCancellationWitness == ~(phase = "Returned" /\ outcome = "Success" /\ Scenario = "Elastic" /\
    "b" \in best.victims /\ placement["b"] = Base["b"] /\ "b" \notin Evicted(placement))
NoProtectionWitness == ~(phase = "Undo" /\ Scenario = "Protected" /\ current = "B" /\ ~validated /\ "c" \in selected)
(* Deliberately false witness invariants, run separately expecting violations. *)
NoAdmissionWitness == ~(phase = "Returned" /\ outcome = "Success" /\ Scenario # "Resize" /\ sawFallback /\ sawRejected)
NoResizeWitness == ~(phase = "Returned" /\ outcome = "Success" /\ Scenario = "Resize" /\ grown)
NoRelocationWitness == ~(phase = "Returned" /\ outcome = "Success" /\ sawRestored /\
    \E t \in Moved(placement) : Node(Base[t]) = Node(placement[t]))
NoPartialCommitWitness == ~(phase = "Done" /\ outcome = "RecoveryFailure" /\ external # {} /\ external # Tasks)
NoUnknownWitness == ~(phase = "Returned" /\ outcome = "Unknown" /\ owner = "None")
=============================================================================
