# bash completion for et. Enable with: source <(et completion bash)
_et() {
	local cur=${COMP_WORDS[COMP_CWORD]} out IFS=$'\n'
	out=$(et __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null)
	if [[ $out == :file ]]; then
		compopt -o default
		COMPREPLY=()
		return
	fi
	COMPREPLY=($(compgen -W "$(cut -f1 <<<"$out")" -- "$cur"))
}
complete -F _et et
