-------------------------- MODULE BackupRetention --------------------------
(* One run writes an agent config several times, once per server, and only   *)
(* the newest Keep backups of a file stay. A person can edit the file at any *)
(* time. Whatever a person wrote and the current run overwrote must still be *)
(* in a backup when the run ends.                                            *)
(*                                                                           *)
(* SkipOwn = FALSE is the old code: it backed up its own half-finished       *)
(* versions too, which pushed the person's file out of the list.             *)
EXTENDS Naturals, Sequences

CONSTANTS Keep, Writes, Edits, SkipOwn

VARIABLES file,     \* [by, n]: who wrote the current version, and which one
          backups,  \* newest last
          own,      \* what this run last wrote, or Nothing
          theirs,   \* person's versions this run overwrote
          left,     \* writes left in this run
          edits,    \* edits the person has left
          n         \* version counter

vars == <<file, backups, own, theirs, left, edits, n>>
V(by, k) == [by |-> by, n |-> k]
Nothing == V("none", 0)

Init == /\ file = V("person", 0)
        /\ backups = <<>> /\ own = Nothing /\ theirs = {}
        /\ left = Writes /\ edits = Edits /\ n = 1

Prune(s) == IF Len(s) > Keep THEN SubSeq(s, Len(s) - Keep + 1, Len(s)) ELSE s

Write == /\ left > 0
         /\ backups' = IF SkipOwn /\ own = file THEN backups ELSE Prune(Append(backups, file))
         /\ theirs' = IF file.by = "person" THEN theirs \cup {file} ELSE theirs
         /\ file' = V("synca", n)
         /\ own' = V("synca", n)
         /\ n' = n + 1
         /\ left' = left - 1
         /\ UNCHANGED edits

Edit == /\ edits > 0 /\ left > 0
        /\ file' = V("person", n)
        /\ n' = n + 1
        /\ edits' = edits - 1
        /\ UNCHANGED <<backups, own, theirs, left>>

Next == Write \/ Edit

Spec == Init /\ [][Next]_vars

InBackups(v) == \E i \in 1..Len(backups) : backups[i] = v
(* The claim holds while a run meets no more person edits than it can keep. *)
PersonsFileKept == \A v \in theirs : InBackups(v)
=============================================================================
