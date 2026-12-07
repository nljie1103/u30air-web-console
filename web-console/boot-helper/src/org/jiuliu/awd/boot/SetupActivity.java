package org.jiuliu.awd.boot;

import android.app.Activity;
import android.os.Bundle;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.view.ViewGroup;
import org.json.JSONObject;

public final class SetupActivity extends Activity {
    private TextView status;
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout layout=new LinearLayout(this);layout.setOrientation(LinearLayout.VERTICAL);
        int pad=(int)(20*getResources().getDisplayMetrics().density);layout.setPadding(pad,pad,pad,pad);
        TextView heading=new TextView(this);heading.setTextSize(22);heading.setText("网页桌面 · 开机辅助组件");layout.addView(heading);
        TextView info=new TextView(this);info.setTextSize(16);
        info.setText("仅连接本机 127.0.0.1:5555，不修改调试设置或系统文件。请先确认设备已启用受信任的本机 ADB，并在弹出的 Android 调试授权提示中自行确认。\n\n授权后，可从 Windows 管理器或网页端开启/关闭设备自启。首次设置必须在设备端完成；实际开机恢复取决于固件和 ADB 在重启后是否可用。");
        layout.addView(info);
        status=new TextView(this);status.setText(getSharedPreferences("boot",0).getString("last","尚未完成连接检测"));layout.addView(status);
        Button button=new Button(this);button.setText("授权并检测本机连接");layout.addView(button,new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,ViewGroup.LayoutParams.WRAP_CONTENT));
        button.setOnClickListener(v->{
            button.setEnabled(false);status.setText("正在连接本机 ADB；如有系统授权提示，请自行确认。");
            new Thread(()->{
                String message;boolean success=false;
                try {
                    JSONObject result=LocalAdb.execute(true);
                    if(!result.optBoolean("prepared"))throw new IllegalStateException("设备未确认辅助组件");
                    if(!getSharedPreferences("boot",0).edit().putBoolean("prepared",true).commit())throw new IllegalStateException("无法保存辅助组件状态");
                    success=true;message=result.optBoolean("enabled")?"设备开机自启已开启":"本机连接检测通过";
                }catch(Exception e) {message="连接未通过："+e.getMessage();}
                final String text=message;final boolean done=success;
                getSharedPreferences("boot",0).edit().putString("last",text).apply();
                runOnUiThread(()->{if(!isDestroyed()){status.setText(text);button.setEnabled(true);if(done)finish();}});
            },"awd-setup").start();
        });
        setContentView(layout);
        button.post(()->{if(!isFinishing()&&!isDestroyed())button.performClick();});
    }
}
