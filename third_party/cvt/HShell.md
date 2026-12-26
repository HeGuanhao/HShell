HShell 基于 charm.land/cvt v1.1.0 的生产源码（保留原 LICENSE 和 NOTICE）。
本地修改涉及 emulator.go 的按需 ANSI 缓冲、utf8.go 中不跨行且不覆盖宽字符的 ASCII 批量绘制、scrollback.go、screen.go 和 history.go 的有界历史存储、样式段及分行重排、snapshot.go 的只读搜索快照，以及 paint.go 供 UI 线程逐行读取当前显示屏和复用历史行缓冲的接口。绘制视图只用于本次绘制，禁止跨 Write、Resize 或滚动复用。同步输出快照同时保留软换行信息，查找与高亮均忽略宽字符移到下一行前留下的占位格。升级依赖时请核验 x/ansi SetDataSize 对 dataLen 的约定，
并重新运行原版 CVT 的滚动、重排、ANSI 回归和 HShell 的 Windows 矩阵。
上游测试夹具与示例未打包进应用。
