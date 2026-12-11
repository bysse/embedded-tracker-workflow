#compdef et
# zsh completion for et. Enable with: source <(et completion zsh)
# (requires compinit, which most zsh setups already run).
_et() {
	local -a lines items
	local line value desc
	lines=("${(@f)$(et __complete "${(@)words[2,CURRENT]}" 2>/dev/null)}")
	if [[ $lines[1] == :file ]]; then
		_files
		return
	fi
	for line in $lines; do
		[[ -z $line ]] && continue
		value=${line%%$'\t'*}
		desc=
		[[ $line == *$'\t'* ]] && desc=${line#*$'\t'}
		items+=("${value//:/\\:}${desc:+:$desc}")
	done
	_describe -t et 'et' items
}
compdef _et et
