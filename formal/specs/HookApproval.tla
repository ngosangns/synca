---------------------------- MODULE HookApproval ----------------------------
(* A hook runs code. The hub file can be rewritten at any time, by an agent  *)
(* included. A person is shown a definition, answers, and only an approved   *)
(* definition may reach an agent's settings.                                 *)
(*                                                                           *)
(* Bound = FALSE is the old `hooks trust`: it read the hub again after the   *)
(* answer and approved whatever was there by then.                           *)
EXTENDS Naturals, FiniteSets

CONSTANTS Defs, Bound

VARIABLES hub,      \* definition in the hub
          prompt,   \* definition on screen, or None
          seen,     \* definitions a person has been shown and approved
          trusted,  \* definition the trust store holds, or None
          planned,  \* definition a sync plan will write, or None
          written   \* definition in the agent's settings, or None

None == "none"
vars == <<hub, prompt, seen, trusted, planned, written>>

Init == /\ hub \in Defs
        /\ prompt = None /\ trusted = None /\ planned = None /\ written = None
        /\ seen = {}

EditHub(d) == /\ hub' = d
              /\ UNCHANGED <<prompt, seen, trusted, planned, written>>

Show == /\ prompt = None
        /\ prompt' = hub
        /\ UNCHANGED <<hub, seen, trusted, planned, written>>

Approve == /\ prompt # None
           /\ seen' = seen \cup {prompt}
           /\ IF Bound
                 THEN trusted' = IF hub = prompt THEN prompt ELSE trusted
                 ELSE trusted' = hub
           /\ prompt' = None
           /\ UNCHANGED <<hub, planned, written>>

Plan == /\ planned' = IF trusted = hub THEN hub ELSE None
        /\ UNCHANGED <<hub, prompt, seen, trusted, written>>

Apply == /\ planned # None
         /\ written' = planned
         /\ planned' = None
         /\ UNCHANGED <<hub, prompt, seen, trusted>>

Next == (\E d \in Defs : EditHub(d)) \/ Show \/ Approve \/ Plan \/ Apply

Spec == Init /\ [][Next]_vars

OnlySeenDefinitionsAreTrusted == trusted # None => trusted \in seen
OnlySeenDefinitionsAreWritten == written # None => written \in seen
=============================================================================
