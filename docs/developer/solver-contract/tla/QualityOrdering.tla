-------------------------- MODULE QualityOrdering --------------------------
(* Copyright 2026 NVIDIA CORPORATION                                    *)
(* SPDX-License-Identifier: Apache-2.0                                  *)
EXTENDS Naturals, FiniteSets, Sequences
CONSTANTS Stage, Mutation
Tasks == {"a","b","c","d","e","f"}
Job(t) == CASE t \in {"a","b"} -> "j1" [] t = "c" -> "j3"
             [] t = "e" -> IF Stage = "BatchDedupe" THEN "j3" ELSE "j5" [] t = "f" -> "j6" [] OTHER -> "j8"
Rank(j) == CASE j = "j1" -> 1 [] j = "j3" -> 3 [] j = "j5" -> 5
               [] j = "j6" -> 6 [] OTHER -> 8
(* Real batch ordinal can interleave elastic and core batches of one job.
   a and b share a job but have distinct batches. Only in BatchDedupe, c/e
   share one job and one atomic batch; B restores e completely after removal. *)
Batch(t) == CASE t = "a" -> 0 [] t = "c" -> 1 [] t = "e" -> IF Stage = "BatchDedupe" THEN 1 ELSE 5
                [] t = "d" -> 2 [] t = "b" -> 3 [] OTHER -> 4
IsA(k) == k = "A"
Affected(k) == CASE
    Stage = "Jobs" -> IF IsA(k) THEN {"a"} ELSE {"a","c"}
 [] Stage = "Evictions" -> IF IsA(k) THEN {"b"} ELSE {"a","b"}
 [] Stage \in {"Relocations","NodePlacement"} -> {"a","b"}
 [] Stage = "Ranks" -> IF IsA(k) THEN {"a","d"} ELSE {"c","e"}
 [] Stage = "PrimaryDominance" -> IF IsA(k) THEN Tasks \ {"b"} ELSE {"b"}
 [] Stage = "BatchInterleave" -> IF IsA(k) THEN {"c","d"} ELSE {"a","b"}
 [] Stage = "Prefix" -> IF IsA(k) THEN {"d"} ELSE {"a","d"}
 [] Stage = "DirectIndirect" -> IF IsA(k) THEN {"b","c"} ELSE {"a","c"}
 [] Stage = "SharedCollateral" -> IF IsA(k) THEN {"a","c","d","f"} ELSE {"a","c","d"}
 [] Stage = "SplitJob" -> IF IsA(k) THEN {"a","b"} ELSE {"a","c"}
 [] Stage = "Cancellation" -> IF IsA(k) THEN {} ELSE {"a"}
 [] Stage = "BatchDedupe" -> IF IsA(k) THEN {"c","e"} ELSE {"c"}
 [] OTHER -> IF IsA(k) THEN {"a"} ELSE {"b"}
(* Selected root final nodes; resize has no newly selected task, but p grows
   in place on root. Root is selected explicitly rather than inferred by delta. *)
RootNodes == IF Stage = "MultiRoot" THEN {"root","root2"} ELSE {"root"}
OriginalNode(t) == IF
    (Stage \in {"BatchInterleave","Prefix","BatchDedupe","ResizeNode"}) \/
    (Stage = "PrimaryDominance" /\ t \in {"a","b"}) \/
    (Stage \in {"DirectIndirect","SplitJob","SharedCollateral"} /\ t = "a") \/
    (Stage = "DirectIndirect" /\ t = "b") \/
    (Stage = "MultiRoot" /\ t = "a")
    THEN IF Stage = "MultiRoot" THEN "root2" ELSE "root" ELSE "off"
(* Shared descendant d has two parents; f is disconnected collateral.
   a is reachable indirectly as well as direct in DirectIndirect. *)
Edges == CASE Stage = "DirectIndirect" -> {<<"c","b">>}
         [] Stage = "SharedCollateral" -> {<<"a","d">>,<<"c","d">>}
         [] OTHER -> {}
Indirect == {edge[2] : edge \in Edges}
Direct(k) == {t \in Affected(k): OriginalNode(t) \in RootNodes}
Secondary(k) == Affected(k) \ Direct(k)
Evicted(k) == CASE Stage = "Evictions" -> IF IsA(k) THEN {} ELSE {"a"}
              [] Stage = "PrimaryDominance" -> IF IsA(k) THEN Tasks \ {"b"} ELSE {}
              [] Stage \in {"Relocations","NodePlacement"} -> {"a"}
              [] Stage = "SharedCollateral" -> {"a"}
              [] OTHER -> {}
(* These sets come from FULL placement identity deltas, not node deltas.
   NodePlacement b changes device/NUMA on the same node; removed reservations
   in Jobs/Ranks are affected but neither relocated nor pod evicted. *)
Relocated(k) == CASE Stage \in {"Relocations","NodePlacement"} ->
                    IF IsA(k) = (Stage = "Relocations") THEN {"a"} ELSE {"a","b"}
                [] Stage = "PrimaryDominance" -> IF IsA(k) THEN Tasks \ {"b"} ELSE {}
                [] OTHER -> {}
Placement(t,k) == IF t = "b" /\ IsA(k) THEN <<"off","gpu1","numa1">>
                  ELSE <<"off","gpu0","numa0">>
Jobs(k) == {Job(t): t \in Secondary(k)}
Ranks(k) == SelectSeq(<<8,6,5,3,1>>, LAMBDA r: \E j \in Jobs(k): Rank(j) = r)
Primary(k) == SelectSeq(<<5,4,3,2,1,0>>, LAMBDA r: \E t \in Direct(k): Batch(t) = r)
SecondaryScore(k) == <<Cardinality(Jobs(k)), Cardinality(Evicted(k) \cap Secondary(k)),
                       Cardinality(Relocated(k) \cap Secondary(k)), Ranks(k)>>
Lex(a,b) == (\E i \in 1..Len(a): i <= Len(b) /\ a[i] < b[i] /\ \A j \in 1..(i-1): a[j] = b[j])
         \/ (Len(a) < Len(b) /\ \A i \in 1..Len(a): a[i] = b[i])
SecondaryLess(a,b) == (\E i \in 1..3: a[i] < b[i] /\ \A j \in 1..(i-1): a[j] = b[j])
          \/ ((\A i \in 1..3: a[i] = b[i]) /\ Lex(a[4],b[4]))
Less(k,l) == Lex(Primary(k),Primary(l)) \/
    (Primary(k) = Primary(l) /\ SecondaryLess(SecondaryScore(k),SecondaryScore(l)))
(* Deliberately wrong alternatives isolate known semantic mistakes. *)
BadDirect(k) == Direct(k) \ Indirect
BadBatches(k) == SelectSeq(<<5,4,3,2,1,0>>, LAMBDA r: \E t \in BadDirect(k): Batch(t) = r)
Collapsed(k) == SelectSeq(<<8,6,5,3,1>>, LAMBDA r: \E t \in Direct(k): Rank(Job(t)) = r)
WithoutCollateral(k) == {Job(t): t \in Secondary(k) \ {"f"}}
Compare(k,l) == CASE
 Mutation = "global-jobs" -> SecondaryLess(SecondaryScore(k),SecondaryScore(l))
 [] Mutation = "job-rank-collapse" -> Lex(Collapsed(k),Collapsed(l))
 [] Mutation = "indirect-wins" -> Lex(BadBatches(k),BadBatches(l))
 [] Mutation = "omit-collateral" -> Cardinality(WithoutCollateral(k)) < Cardinality(WithoutCollateral(l))
 [] Mutation = "node-only-relocation" -> SecondaryLess([SecondaryScore(k) EXCEPT ![3] = 0], [SecondaryScore(l) EXCEPT ![3] = 0])
 [] OTHER -> Less(k,l)
VARIABLE winner
vars == <<winner>>
Init == winner = "None"
(* Ties choose A. Every negative changes the selected winner and must violate
   an independently stated expected result, with a non-initial trace. *)
Choose == /\ winner = "None"
    /\ winner' = (IF Mutation = "invert"
                  THEN IF Less("B","A") THEN "A" ELSE "B"
                  ELSE IF Compare("B","A") THEN "B" ELSE "A")
Next == Choose
Spec == Init /\ [][Next]_vars
Expected == IF Stage \in {"Ranks","SharedCollateral","MultiRoot","DirectIndirect","NodePlacement"} THEN "B" ELSE "A"
ExpectedWinner == winner # "None" => winner = Expected
RankExample == Stage = "Ranks" => Ranks("A") = <<8,1>> /\ Ranks("B") = <<5,3>>
FixtureSemantics ==
 /\ \A x,y \in Tasks: Batch(x) = Batch(y) => Job(x) = Job(y)
 /\ \A k \in {"A","B"}: Direct(k) \cap Secondary(k) = {} /\ Direct(k) \cup Secondary(k) = Affected(k)
 /\ (Stage = "PrimaryDominance" => Primary("A") = <<0>> /\ Primary("B") = <<3>> /\ SecondaryScore("A")[1] > SecondaryScore("B")[1])
 /\ (Stage = "BatchInterleave" => Primary("A") = <<2,1>> /\ Primary("B") = <<3,0>> /\ Job("a") = Job("b"))
 /\ (Stage = "DirectIndirect" => "b" \in Direct("A") \cap Indirect /\ "b" \notin Secondary("A"))
 /\ (Stage = "SharedCollateral" => {"d","f"} \subseteq Secondary("A") /\ "f" \notin Indirect /\ Cardinality({e \in Edges: e[2] = "d"}) = 2)
 /\ (Stage = "SplitJob" => Direct("A") = {"a"} /\ Secondary("A") = {"b"} /\ Jobs("A") = {"j1"})
 /\ (Stage = "Cancellation" => Affected("A") = {} /\ Primary("A") = <<>> /\ Jobs("A") = {})
 /\ (Stage = "BatchDedupe" => Job("c") = Job("e") /\ Primary("A") = <<1>> /\ Primary("B") = <<1>>)
 /\ (Stage = "NodePlacement" => Placement("b","A")[1] = Placement("b","B")[1] /\ Placement("b","A") # Placement("b","B") /\ "b" \in Relocated("A"))
 /\ (Stage = "ResizeNode" => Direct("A") = {"a"} /\ Primary("A") = <<0>>)
 /\ (Stage = "MultiRoot" => OriginalNode("a") = "root2" /\ Direct("A") = {"a"})
NoQualityWitness == winner = "None"
=============================================================================
