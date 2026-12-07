package org.jiuliu.awd.boot;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

public final class BootReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context,Intent intent) {
        if(Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction())
            &&context.getSharedPreferences("boot",0).getBoolean("prepared",false)) {
            // BootCompleted is sent by Android; the receiver is not exported.
            // No launch is attempted before the owner explicitly sets up the app.
            try {context.startForegroundService(new Intent(context,BootService.class));}
            catch(IllegalStateException|SecurityException e) {
                context.getSharedPreferences("boot",0).edit().putString("last","系统未允许启动辅助服务").apply();
            }
        }
    }
}
