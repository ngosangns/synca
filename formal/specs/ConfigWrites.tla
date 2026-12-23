---------------------------- MODULE ConfigWrites ----------------------------
(* Several synca processes add a server to one config file. Each reads the   *)
(* file, adds its entry and renames a new file into place. The rename is     *)
(* atomic; the read-modify-write is not.                                     *)
(*                                                                           *)
(* Locked = FALSE is the old code without write.lock.                        *)
EXTENDS FiniteSets

CONSTANTS Procs, Locked

VARIABLES file, local, pc, lock

None == "none"
vars == <<file, local, pc, lock>>

Init == /\ file = {}
        /\ local = [p \in Procs |-> {}]
        /\ pc = [p \in Procs |-> "start"]
        /\ lock = None

Acquire(p) == /\ pc[p] = "start"
              /\ Locked => lock = None
              /\ lock' = IF Locked THEN p ELSE lock
              /\ pc' = [pc EXCEPT ![p] = "read"]
              /\ UNCHANGED <<file, local>>

Read(p) == /\ pc[p] = "read"
           /\ local' = [local EXCEPT ![p] = file]
           /\ pc' = [pc EXCEPT ![p] = "write"]
           /\ UNCHANGED <<file, lock>>

Write(p) == /\ pc[p] = "write"
            /\ file' = local[p] \cup {p}
            /\ lock' = IF Locked THEN None ELSE lock
            /\ pc' = [pc EXCEPT ![p] = "done"]
            /\ UNCHANGED local

Next == \E p \in Procs : Acquire(p) \/ Read(p) \/ Write(p)

Spec == Init /\ [][Next]_vars /\ WF_vars(Next)

NoLostUpdate == (\A p \in Procs : pc[p] = "done") => file = Procs
AllFinish == <>(\A p \in Procs : pc[p] = "done")
=============================================================================
