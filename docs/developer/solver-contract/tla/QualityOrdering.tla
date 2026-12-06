-------------------------- MODULE QualityOrdering --------------------------
(* Copyright 2026 NVIDIA CORPORATION                                    *)
(* SPDX-License-Identifier: Apache-2.0                                  *)
EXTENDS Naturals, FiniteSets, Sequences
CONSTANTS Stage, Mutation
(* Roles are stage-local fixtures. In Ranks all affected tasks are reservation
   removals; Jobs additionally removes reservation c; no running pod eviction
   or reservation relocation is inferred from these removals.
   Distinct UID identities, final actual effects after cancellation. Task b is
   reservation-only in the eviction case. Actual eviction is supplied separately
   from relocation, allowing same-placement eviction/restart effects. *)
Job(t) == CASE t \in {"a","b"} -> "j1" [] t = "c" -> "j3"
             [] t = "e" -> "j5" [] OTHER -> "j8"
Rank(j) == CASE j = "j1" -> 1 [] j = "j3" -> 3 [] j = "j5" -> 5 [] OTHER -> 8
Effects(k) == CASE
    Stage = "Jobs" -> [affected |-> IF k = "A" THEN {"a"} ELSE {"a","c"},
                       evicted |-> {"a"}, relocated |-> {}]
 [] Stage = "Evictions" -> [affected |-> IF k = "A" THEN {"b"} ELSE {"a","b"},
                       evicted |-> IF k = "A" THEN {} ELSE {"a"}, relocated |-> {"b"}]
 [] Stage = "Relocations" -> [affected |-> {"a","b"}, evicted |-> {"a"},
                       relocated |-> IF k = "A" THEN {"a"} ELSE {"a","b"}]
 [] OTHER -> [affected |-> IF k = "A" THEN {"a","d"} ELSE {"c","e"},
              evicted |-> {}, relocated |-> {}]
Jobs(k) == {Job(t) : t \in Effects(k).affected}
Ranks(k) == SelectSeq(<<8,5,3,1>>, LAMBDA r: \E j \in Jobs(k): Rank(j) = r)
Score(k) == <<Cardinality(Jobs(k)), Cardinality(Effects(k).evicted),
              Cardinality(Effects(k).relocated), Ranks(k)>>
Lex(a,b) == \E i \in 1..Len(a): a[i] < b[i] /\ \A j \in 1..(i-1): a[j] = b[j]
Less(a,b) == (\E i \in 1..3: a[i] < b[i] /\ \A j \in 1..(i-1): a[j] = b[j])
          \/ ((\A i \in 1..3: a[i] = b[i]) /\ Lex(a[4],b[4]))
(* Mutation changes candidate comparison; independent expected answers below
   assert each criterion's orientation without calling Less again. *)
VARIABLE winner
vars == <<winner>>
Init == winner = "None"
Choose == /\ winner = "None"
    /\ winner' = (IF Mutation = "invert"
                  THEN IF Less(Score("A"),Score("B")) THEN "B" ELSE "A"
                  ELSE IF Less(Score("A"),Score("B")) THEN "A" ELSE "B")
Next == Choose
Spec == Init /\ [][Next]_vars
ExpectedWinner == winner # "None" => winner = IF Stage = "Ranks" THEN "B" ELSE "A"
RankExample == Stage = "Ranks" => Ranks("A") = <<8,1>> /\ Ranks("B") = <<5,3>>
NoQualityWitness == winner = "None"
=============================================================================
