---------------------------- MODULE SkillReplace ----------------------------
(* An agent's skill folder is replaced by a link to the canonical copy:      *)
(* back up if the two differ, move the folder aside, create the link, delete *)
(* what was moved aside. The process can die between any two steps, and the  *)
(* next run starts over. The person's content must survive every history.    *)
(*                                                                           *)
(* Guarded = FALSE is the old code: it replaced whatever was at the path.    *)
EXTENDS FiniteSets

CONSTANTS Contents, Guarded, Overwrite

VARIABLES agent,    \* what is at the agent path: a content, "link" or "none"
          canon,    \* content of the canonical copy
          aside,    \* set-aside folders left on disk
          backups,  \* contents saved in the backup directory
          pc,
          original  \* what the agent folder held at the start

vars == <<agent, canon, aside, backups, pc, original>>

Init == /\ agent \in Contents
        /\ canon \in Contents
        /\ original = agent
        /\ aside = {} /\ backups = {}
        /\ pc = "check"

Check == /\ pc = "check"
         /\ CASE agent = "link" -> pc' = "done" /\ UNCHANGED backups
              [] agent = "none" -> pc' = "link" /\ UNCHANGED backups
              [] ~Guarded \/ agent = canon -> pc' = "move" /\ UNCHANGED backups
              [] Overwrite -> backups' = backups \cup {agent} /\ pc' = "move"
              [] OTHER -> pc' = "done" /\ UNCHANGED backups
         /\ UNCHANGED <<agent, canon, aside, original>>

Move == /\ pc = "move"
        /\ aside' = aside \cup {agent}
        /\ agent' = "none"
        /\ pc' = "link"
        /\ UNCHANGED <<canon, backups, original>>

Link == /\ pc = "link"
        /\ agent' = "link"
        /\ pc' = "clean"
        /\ UNCHANGED <<canon, aside, backups, original>>

(* Only the folder this run moved is removed. After a crash it stays. *)
Clean == /\ pc = "clean"
         /\ aside' = aside \ {original}
         /\ pc' = "done"
         /\ UNCHANGED <<agent, canon, backups, original>>

Crash == /\ pc \notin {"done", "check"}
         /\ pc' = "check"
         /\ UNCHANGED <<agent, canon, aside, backups, original>>

Next == Check \/ Move \/ Link \/ Clean \/ Crash

Spec == Init /\ [][Next]_vars

Survives == original \in ({agent, canon} \cup aside \cup backups)
KeptUnlessAsked == (~Overwrite /\ original # canon) => agent = original
=============================================================================
