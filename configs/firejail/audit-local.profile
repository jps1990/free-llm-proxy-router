# Profil Firejail : durcissement de l'audit lecture seule. Il NE coupe PAS le
# réseau (il faut joindre le routeur et Ollama sur 127.0.0.1) : la coupure
# d'Internet vient du pare-feu par UID posé par audit-sandbox-setup.sh.
# Les chemins read-only / whitelist sont passés en arguments par audit-sandbox-run.sh
include disable-common.inc
include disable-programs.inc

caps.drop all
nonewprivs
noroot
seccomp
private-dev
private-tmp
memory-deny-write-execute