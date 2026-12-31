const button = document.querySelector("#theme");
const root = document.documentElement;
const dark = matchMedia("(prefers-color-scheme: dark)");
function apply(value) {
	root.classList.toggle("dark", value);
	button.setAttribute("aria-pressed", String(value));
}
apply(dark.matches);
dark.addEventListener("change", event => apply(event.matches));
button.addEventListener("click", () => apply(!root.classList.contains("dark")));
button.hidden = false;
