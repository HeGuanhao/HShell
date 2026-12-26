# HShell 内置等宽字体

下列三个 ZIP 各包含官方未经修改的 Regular、Medium、Bold 三个静态 TTF 和同一提交中的原始版权与许可文本。归档中的许可统一命名为“字体名-OFL.txt”。字体均采用 [SIL Open Font License 1.1](https://openfontlicense.org/open-font-license-official-text/)。这些许可证适用于各自的字体。

- [JetBrainsMono 字体](https://github.com/JetBrains/JetBrainsMono/tree/cd5227bd1f61dff3bbd6c814ceaf7ffd95e947d9/fonts/ttf) · [许可](https://github.com/JetBrains/JetBrainsMono/blob/cd5227bd1f61dff3bbd6c814ceaf7ffd95e947d9/OFL.txt)
- [SourceCodePro 字体](https://github.com/adobe-fonts/source-code-pro/tree/803b7e23ec97ae58b6232ea76519a76d428ba268/TTF) · [许可](https://github.com/adobe-fonts/source-code-pro/blob/803b7e23ec97ae58b6232ea76519a76d428ba268/LICENSE.md)
- [IBMPlexMono 字体](https://github.com/IBM/plex/tree/73100777cf169aeaf7a71a2648dbc936d1defbaf/packages/plex-mono/fonts/complete/ttf) · [许可](https://github.com/IBM/plex/blob/73100777cf169aeaf7a71a2648dbc936d1defbaf/LICENSE.txt)

程序仅在选用时从内嵌资源加载，通过 Win32 私有字体接口供本进程使用。构建和运行都不需要下载字体。原系统字体没有随 HShell 分发。

更换字库时保留原始文件和许可，复核 GDI 家族名称及字重，更新下列摘要，并在项目根目录运行 `./tools/notices.ps1` 同步“帮助 → 第三方许可”。

## 原始文件的 SHA-256

```text
a0bf60ef0f83c5ed4d7a75d45838548b1f6873372dfac88f71804491898d138f  JetBrainsMono-Regular.ttf
31c92d01a8a08528b718a43addf0ad3df0af2ca4b7b3290a452f70f358e14d3d  JetBrainsMono-Medium.ttf
5590990c82e097397517f275f430af4546e1c45cff408bde4255dad142479dcb  JetBrainsMono-Bold.ttf
30f0c136e3c88e422d0791acd97238870f9054a9729bc34cf2ff0d4ed8cac4ad  JetBrainsMono-OFL.txt
74bd80d3e42a08517cd7e1108ba3d86f2da29ac0f3065be95e0357956ab9db37  SourceCodePro-Regular.ttf
f9dbc746f60c83f5cb1503b19f90729d8195cab6bb67f2b861d4eb257ed86536  SourceCodePro-Medium.ttf
b2095e0d657e6d28dc32444a9dacabab0c9241d0bf39d96371756cc9bdbc3a5f  SourceCodePro-Bold.ttf
7c940e28a5388e9bba866cf0e408edda45fe0899ba98665b8f6ab31dc5e4b8ff  SourceCodePro-OFL.txt
7c6fbddca4b700be918f5f6183d9bd4464fa427fe435f0b480d77fe2bb8c5a43  IBMPlexMono-Regular.ttf
98fbd727aae340b236955879dabed4d991aac9e8e90b3b2a67ce4a59221cc97c  IBMPlexMono-Medium.ttf
74e5eedcfa4596497d34e19023cabdabd3a8c852b903007a5654a59591a72ffb  IBMPlexMono-Bold.ttf
7e6b2818edbd8f6a01ae80641cc8f16a51080d08fb4e532be3a0b6f74adb07da  IBMPlexMono-OFL.txt
```
