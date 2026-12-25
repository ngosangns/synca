----------------------------- MODULE HookApply -----------------------------
(* One hook is synced to one agent file. synca keeps its own record of the   *)
(* entries it wrote, so it can later replace or remove them and leave the    *)
(* person's alone. Writing the file and saving the record are two steps, and *)
(* the process can die between any two. The hub can change between runs.     *)
(*                                                                           *)
(* Journal = FALSE is the old code: file first, record after. A run killed   *)
(* in between left synca's own entry looking like the person's.              *)
EXTENDS FiniteSets

CONSTANTS Defs, Journal

VARIABLES hub,      \* definition in the hub, or None
          file,     \* definitions in the agent file
          record,   \* what synca recorded: [def, adopted], or NoRec
          pending,  \* definition about to be written, or None
          plan,     \* [file, record] the running sync will save
          pc

None == "none"
NoRec == [def |-> None, adopted |-> FALSE]
vars == <<hub, file, record, pending, plan, pc>>

Entry(d, a) == [def |-> d, adopted |-> a]
NoPlan == [file |-> {}, record |-> NoRec]

Init == /\ hub \in Defs
        /\ file = {} /\ record = NoRec /\ pending = None
        /\ plan = NoPlan /\ pc = "idle"

(* A load records a pending entry that did reach the file. *)
Loaded == IF pending # None /\ pending \in file THEN Entry(pending, FALSE) ELSE record

(* The record may only be changed by the next run, so a definition that was  *)
(* already there without one is the person's: it is adopted, never removed.  *)
Planned ==
    LET r == Loaded
        ours == r # NoRec /\ ~r.adopted
    IN IF hub = None
          THEN [file |-> IF ours THEN file \ {r.def} ELSE file, record |-> NoRec]
       ELSE IF r # NoRec /\ r.def = hub
          THEN [file |-> file \cup {hub}, record |-> r]
       ELSE IF hub \in file
          THEN [file |-> file, record |-> Entry(hub, TRUE)]
       ELSE [file |-> (IF ours THEN file \ {r.def} ELSE file) \cup {hub},
             record |-> Entry(hub, FALSE)]

Start == /\ pc = "idle"
         /\ plan' = Planned
         /\ record' = Loaded
         /\ pc' = IF Planned.file # file THEN "journal" ELSE "save"
         /\ UNCHANGED <<hub, file, pending>>

Note == /\ pc = "journal"
        /\ pending' = IF Journal /\ hub # None THEN hub ELSE None
        /\ pc' = "write"
        /\ UNCHANGED <<hub, file, record, plan>>

Write == /\ pc = "write"
         /\ file' = plan.file
         /\ pc' = "save"
         /\ UNCHANGED <<hub, record, pending, plan>>

Save == /\ pc = "save"
        /\ record' = plan.record
        /\ pending' = None
        /\ plan' = NoPlan
        /\ pc' = "idle"
        /\ UNCHANGED <<hub, file>>

Crash == /\ pc # "idle"
         /\ plan' = NoPlan
         /\ pc' = "idle"
         /\ UNCHANGED <<hub, file, record, pending>>

(* The hub is edited between runs: the hook is replaced or removed. *)
EditHub(d) == /\ pc = "idle"
              /\ hub' = d
              /\ UNCHANGED <<file, record, pending, plan, pc>>

Next == Start \/ Note \/ Write \/ Save \/ Crash \/ (\E d \in Defs \cup {None} : EditHub(d))

Spec == Init /\ [][Next]_vars

(* Nobody but synca writes here, so whatever is in the file must be something *)
(* synca still knows it wrote, or is about to record.                         *)
Recorded == IF Loaded # NoRec /\ ~Loaded.adopted THEN {Loaded.def} ELSE {}
NoOrphan == pc = "idle" => file \subseteq Recorded
=============================================================================
