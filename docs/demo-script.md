# Demo guide

Use these steps for a live demo or a short video. Start the system with `make up` and open <http://localhost:8080>. The interface is in Persian, so each step gives the Persian label to look for.

1. **Independent servers.** Show the output of `docker compose ps`: five separate containers. In `docker-compose.yml`, show that each server has its own volume.
2. **Success.** Submit the default form. Point out the three cards marked «تأیید شد», the three different thread numbers (نخ), and the three Hold requests starting at almost the same time in the event table.
3. **No capacity.** Open the test page («آزمایش سرورها»). Use the three links for a full flight, hotel and conference, and submit each form. Show that the other two bookings were cancelled.
4. **Capacity.** At the bottom of the same page, show that the failed bookings used no capacity.
5. **Slow server.** For the hotel, choose «تأخیر در پاسخ» with 6000 milliseconds, apply it and submit a booking. The page updates by itself, and the booking is cancelled after about 4 seconds. Set the hotel back to «عادی».
6. **Lost reply.** For the flight, choose «قطع ارتباط پس از ثبت» with a count of 1, apply it and submit a booking. The flight card shows 2 attempts, but only one seat is used.
7. **Server really down.** Stop the hotel, submit a booking, then start the hotel again. The hotel card shows «سرور در دسترس نبود» and the other two bookings are cancelled.

   ```bash
   docker compose stop hotel
   docker compose start hotel
   ```

8. **TPM crash.** Do this within 60 seconds, or the hold expires and the booking is cancelled.
   1. For the hotel, choose «پاسخ ناموفق» for the Confirm operation and apply it.
   2. Submit a booking and wait for «در حال تأیید نهایی».
   3. Run the command below.
   4. Set the hotel back to «عادی».

   The booking is then confirmed, and the event table shows that it continued after the restart.

   ```bash
   docker compose kill tpm && docker compose start tpm
   ```

9. **All scenarios.** Finish with `make scenarios`, which runs all nine scenarios.
