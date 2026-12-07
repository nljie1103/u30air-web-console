package org.jiuliu.awd.boot;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.os.IBinder;
import org.json.JSONObject;
import java.util.concurrent.atomic.AtomicBoolean;

public final class BootService extends Service {
    private final AtomicBoolean running=new AtomicBoolean();
    private volatile boolean cancelled;
    private Thread worker;
    @Override public int onStartCommand(Intent intent,int flags,int startId) {
        NotificationManager manager=getSystemService(NotificationManager.class);
        manager.createNotificationChannel(new NotificationChannel("boot","网页桌面开机恢复",NotificationManager.IMPORTANCE_LOW));
        PendingIntent open=PendingIntent.getActivity(this,0,new Intent(this,SetupActivity.class),PendingIntent.FLAG_IMMUTABLE);
        startForeground(21,new Notification.Builder(this,"boot")
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setContentTitle("Android Web Desktop")
            .setContentText("正在检查开机自启设置").setContentIntent(open).build());
        if(!running.compareAndSet(false,true))return START_NOT_STICKY;
        worker=new Thread(()->{
            String status="开机恢复失败：本机 ADB 或设备服务不可用";
            try {
                // Bounded retries for delayed adbd, hotspot and network setup.
                for(int i=0;i<12&&!cancelled;i++) {
                    try {
                        JSONObject result=LocalAdb.execute(false);
                        String state=result.optString("result");
                        if("disabled".equals(state)){status="自启已关闭";break;}
                        if("running".equals(state)||"started".equals(state)){status="本次开机网页服务已就绪";break;}
                    }catch(Exception ignored){}
                    if(i<11)Thread.sleep(5000);
                }
            }catch(InterruptedException e){Thread.currentThread().interrupt();}
            finally {
                getSharedPreferences("boot",0).edit().putString("last",status).apply();
                stopSelf();
            }
        },"awd-boot");worker.start();
        return START_NOT_STICKY;
    }
    @Override public void onDestroy(){cancelled=true;if(worker!=null)worker.interrupt();super.onDestroy();}
    @Override public IBinder onBind(Intent intent){return null;}
}
