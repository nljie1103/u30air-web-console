package org.jiuliu.awd.boot;

import android.app.Activity;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import org.json.JSONObject;

public final class SetupActivity extends Activity {
    private TextView status;
    private ProgressBar progress;
    private Button retry;
    private boolean checking;
    private final Handler handler=new Handler(Looper.getMainLooper());
    private int dp(float n){return Math.round(n*getResources().getDisplayMetrics().density);}
    private GradientDrawable background(int color,int radius,int stroke){
        GradientDrawable d=new GradientDrawable();d.setColor(color);d.setCornerRadius(dp(radius));
        if(stroke!=0)d.setStroke(dp(1),stroke);return d;
    }
    private TextView text(String value,int size,int color,boolean bold){
        TextView t=new TextView(this);t.setText(value);t.setTextSize(size);t.setTextColor(color);
        if(bold)t.setTypeface(Typeface.DEFAULT,Typeface.BOLD);
        t.setLineSpacing(dp(3),1f);return t;
    }
    private void add(LinearLayout root,View view,int gap){
        LinearLayout.LayoutParams p=new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,ViewGroup.LayoutParams.WRAP_CONTENT);
        p.topMargin=dp(gap);root.addView(view,p);
    }
    @Override public void onCreate(Bundle state){
        super.onCreate(state);
        int ink=Color.rgb(25,37,55),muted=Color.rgb(81,98,120),white=Color.WHITE;
        getWindow().setStatusBarColor(white);getWindow().setNavigationBarColor(white);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR);
        ScrollView scroll=new ScrollView(this);scroll.setFillViewport(true);scroll.setBackgroundColor(Color.rgb(245,247,250));
        LinearLayout root=new LinearLayout(this);root.setOrientation(LinearLayout.VERTICAL);root.setGravity(Gravity.CENTER_HORIZONTAL|Gravity.CENTER_VERTICAL);
        root.setPadding(dp(16),dp(20),dp(16),dp(20));scroll.addView(root);
        LinearLayout card=new LinearLayout(this);card.setOrientation(LinearLayout.VERTICAL);card.setPadding(dp(20),dp(20),dp(20),dp(16));
        card.setBackground(background(white,16,Color.rgb(226,232,240)));
        int width=Math.min(dp(420),Math.max(dp(220),getResources().getDisplayMetrics().widthPixels-dp(32)));
        root.addView(card,new LinearLayout.LayoutParams(width,ViewGroup.LayoutParams.WRAP_CONTENT));
        add(card,text("ANDROID WEB DESKTOP",12,muted,true),0);
        add(card,text("开机自启设置",24,ink,true),8);
        add(card,text("正在准备普通 ADB 自启。仅连接设备本机，不修改系统调试设置。",14,muted,false),8);
        progress=new ProgressBar(this,null,android.R.attr.progressBarStyleHorizontal);progress.setIndeterminate(true);
        progress.setIndeterminateTintList(ColorStateList.valueOf(Color.rgb(37,99,235)));add(card,progress,16);
        status=text("准备连接…",14,ink,true);status.setPadding(dp(12),dp(12),dp(12),dp(12));status.setBackground(background(Color.rgb(239,246,255),9,0));add(card,status,12);
        add(card,text("若 Android 弹出调试授权，请在系统窗口确认。完成后本页面自动关闭；如失败，可在此重试。",13,muted,false),12);
        retry=new Button(this);retry.setText("重新检测");retry.setAllCaps(false);retry.setTextColor(white);
        retry.setBackground(background(Color.rgb(32,43,64),9,0));retry.setMinHeight(dp(48));retry.setOnClickListener(v->check());add(card,retry,12);
        Button close=new Button(this);close.setText("关闭");close.setAllCaps(false);close.setTextColor(ink);
        close.setBackground(background(white,9,Color.rgb(226,232,240)));close.setMinHeight(dp(44));close.setOnClickListener(v->finish());add(card,close,8);
        setContentView(scroll);
        retry.post(()->{if(!isFinishing()&&!isDestroyed())check();});
    }
    private void check(){
        if(checking||isFinishing()||isDestroyed())return;
        checking=true;retry.setEnabled(false);progress.setVisibility(View.VISIBLE);
        status.setText("正在检测本机 ADB…\n若系统要求，请确认授权。");
        new Thread(()->{
            boolean success=false;String message;
            try{
                JSONObject result=LocalAdb.execute(true);
                if(!result.optBoolean("prepared"))throw new IllegalStateException("设备未确认辅助组件");
                if(!getSharedPreferences("boot",0).edit().putBoolean("prepared",true).commit())throw new IllegalStateException("无法保存辅助组件状态");
                success=true;message=result.optBoolean("enabled")?"开机自启已开启":"本机连接检测通过";
            }catch(Exception e){message="检测失败："+e.getMessage();}
            final boolean done=success;final String result=message;
            getSharedPreferences("boot",0).edit().putString("last",result).apply();
            runOnUiThread(()->{
                checking=false;
                if(isDestroyed()||isFinishing())return;
                status.setText(result);progress.setVisibility(View.GONE);
                retry.setEnabled(!done);
                if(done)handler.postDelayed(()->{if(!isDestroyed()&&!isFinishing())finish();},650);
            });
        },"awd-setup").start();
    }
    @Override protected void onDestroy(){handler.removeCallbacksAndMessages(null);super.onDestroy();}
}
