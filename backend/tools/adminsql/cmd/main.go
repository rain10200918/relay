// Invoked by scripts/admin-sql.sh. Input comes from the wrapper's pipe so that
// the password never appears in command-line arguments or environment variables.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"

	"relay/internal/fault"
	"relay/tools/adminsql"
)

func main() {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprintln(os.Stderr, "请使用 bash scripts/admin-sql.sh 交互输入")
		os.Exit(1)
	}
	in := bufio.NewScanner(os.Stdin)
	var fields [3]string
	for i := range fields {
		if !in.Scan() {
			fmt.Fprintln(os.Stderr, "缺少管理员信息")
			os.Exit(1)
		}
		fields[i] = in.Text()
	}
	sql, code, err := adminsql.Prepare(context.Background(), fields[0], fields[1], fields[2])
	if err != nil {
		var f *fault.Error
		if errors.As(err, &f) {
			fmt.Fprintln(os.Stderr, f.Message)
		} else {
			fmt.Fprintln(os.Stderr, "无法生成 SQL")
		}
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "请另行保存密码恢复码，仅用于忘记密码时找回账号。")
	fmt.Fprintln(os.Stderr, code)
	fmt.Fprintln(os.Stderr, "以下 SQL 尚未执行，请核对目标数据库后自行执行。")
	fmt.Println(sql)
}
