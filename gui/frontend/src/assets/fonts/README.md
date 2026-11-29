# GUI fonts

The GUI's monospace font, bundled so code, tool output and icons look the same on every system without installing anything. `src/app.css` loads these files with `@font-face`; Vite bundles them into `dist/`, which `rho-gui` embeds.

| File | What it is | Licence |
|---|---|---|
| `JetBrainsMonoNL-{Regular,Bold,Italic,BoldItalic}.woff2` | [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) 2.304, the NL (no ligatures) styles, converted from the release's TTFs | SIL Open Font License 1.1, [OFL.txt](OFL.txt) |
| `NerdFontIcons.woff2` | The icons of JetBrainsMonoNL Nerd Font Mono, [Nerd Fonts](https://github.com/ryanoasis/nerd-fonts) 3.5.1: the code points plain JetBrains Mono NL lacks, without Font Logos (U+F300 to U+F385), whose licence is unclear. The Mono variant sizes each icon to one cell (600 of 1000 units), so columns stay aligned | Nerd Fonts' patcher: MIT, [LICENSE-NerdFonts.txt](LICENSE-NerdFonts.txt); the font: OFL 1.1; the icon sets: see below |

The icons file is used for the code points JetBrains Mono does not have, so only icons come from it.

Icon sets in `NerdFontIcons.woff2` and their licences, as listed by Nerd Fonts 3.5.1:

| Icon set | Upstream | Licence |
|---|---|---|
| Codicons | https://github.com/microsoft/vscode-codicons | CC BY 4.0 |
| Devicons | https://github.com/devicons/devicon | MIT |
| extraglyphs | https://github.com/source-foundry/Hack | MIT |
| Font Awesome | https://github.com/FortAwesome/Font-Awesome | CC BY 4.0 |
| Font Awesome Extension | https://github.com/AndreLZGava/font-awesome-extension | MIT |
| Material Design Icons | https://github.com/Templarian/MaterialDesign-Font | Apache 2.0 |
| Octicons | https://github.com/primer/octicons | MIT |
| Seti UI and Nerd Fonts' own | https://github.com/jesseweed/seti-ui | MIT |
| Pomicons | https://github.com/gabrielelana/pomicons | OFL 1.1 |
| Powerline Extra Symbols | https://github.com/ryanoasis/powerline-extra-symbols | MIT |
| Powerline Symbols | https://github.com/powerline/powerline | MIT |
| Power Symbols (IEC) | https://github.com/jloughry/Unicode | MIT |
| Weather Icons | https://github.com/erikflowers/weather-icons | OFL 1.1 |

## Updating

The files are made with `woff2_compress` (Google's woff2) and `pyftsubset` (fontTools, with brotli). In bash, from an empty directory, with the release archives `JetBrainsMono-2.304.zip` (JetBrains) and `JetBrainsMono.tar.xz` (Nerd Fonts) in it:

```bash
unzip -q JetBrainsMono-2.304.zip -d jb
mkdir nf && tar -xJf JetBrainsMono.tar.xz -C nf
for s in Regular Bold Italic BoldItalic; do
  cp jb/fonts/ttf/JetBrainsMonoNL-$s.ttf . && woff2_compress JetBrainsMonoNL-$s.ttf && rm JetBrainsMonoNL-$s.ttf
done
python3 - <<'EOF'
from fontTools.ttLib import TTFont
patched = TTFont("nf/JetBrainsMonoNLNerdFontMono-Regular.ttf").getBestCmap()
plain = TTFont("jb/fonts/ttf/JetBrainsMonoNL-Regular.ttf").getBestCmap()
icons = sorted(c for c in patched if c not in plain and not 0xF300 <= c <= 0xF385)
open("icons.txt", "w").write("".join("U+%04X\n" % c for c in icons))
EOF
pyftsubset nf/JetBrainsMonoNLNerdFontMono-Regular.ttf --unicodes-file=icons.txt \
  --layout-features='*' --glyph-names --notdef-outline --name-IDs='*' --name-legacy --name-languages='*' \
  --flavor=woff2 --output-file=NerdFontIcons.woff2
cp jb/OFL.txt OFL.txt
```

`LICENSE-NerdFonts.txt` is the `LICENSE` file of the Nerd Fonts release archives. Update the versions above and the icon set table from the Nerd Fonts archive's `README.md` when the files change.
